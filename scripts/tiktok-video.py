"""Build vertical 1080x1920 TikTok cuts of the WireDraft walkthrough.

1. Record a high-resolution take with its timeline (clicks, cables, step marks):
       MEDIA_SCALE=1.5 node scripts/readme-media.mjs
2. Render the variants (narration from ElevenLabs, music and effects synthesised here,
   ffmpeg in the linuxserver/ffmpeg Docker image):
       ELEVENLABS_API_KEY=... python scripts/tiktok-video.py
Output in .quality-data/tiktok/: one MP4 per hook variant, a cover image, and post text.
Narration and captions name no hardware vendors; catalog text is blurred during the take.
"""
import base64, hashlib, json, os, shutil, subprocess, urllib.request, wave
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFilter, ImageFont

ROOT = Path(__file__).resolve().parent.parent
REC = ROOT / ".quality-data/readme-video"
OUT = ROOT / ".quality-data/tiktok"
VOICE = "nPczCjzI2devNBz1zQrb"  # ElevenLabs premade "Brian"
VOICE_SETTINGS = {"stability": 0.3, "similarity_boost": 0.8, "style": 0.55, "use_speaker_boost": True, "speed": 1.07}
FPS, BPM = 30, 120
BEAT = 60 / BPM
ACCENT = "&HC8D942&"  # #42d9c8, ASS colours are BGR
FONT_DIR = Path("C:/Windows/Fonts")

HOOKS = {
    "nospreadsheet": ("I mapped a whole server room without a single spreadsheet.", "NO MORE RACK\\NSPREADSHEETS", True),
}
# (id, narration, on-screen chip)
BODY = [
    ("intro", "This is WireDraft. A free rack planner that runs in your browser.", None),
    ("fill", "Right-click a rack slot, pick real hardware, and it's mounted.", "HARDWARE CATALOG"),
    ("cluster", "Pair your firewalls. Stack your switches.", "HA PAIR  ·  STACK"),
    ("cabling", "Then cable it all up, right through the patch panels.", "PATCH PANELS"),
    ("vlan", "VLANs per port.", "VLAN PER PORT"),
    ("trace", "And trace any path, in one click.", "PATH TRACE"),
    ("cta", "Free and open source. Search WireDraft on GitHub.", None),
]
LINK = "github.com/arumes31/wiredraft"
TRACE_SILENCE = 0.5  # music drops out before the trace reveal


# ---------- narration ----------
def tts(text, prev_text, next_text):
    body = {"text": text, "model_id": "eleven_multilingual_v2", "previous_text": prev_text, "next_text": next_text,
            "voice_settings": VOICE_SETTINGS}
    cache = OUT / "tts" / (hashlib.sha256(json.dumps(body, sort_keys=True).encode()).hexdigest()[:16] + ".json")
    if not cache.exists():  # cached so re-renders spend no credits
        req = urllib.request.Request(
            f"https://api.elevenlabs.io/v1/text-to-speech/{VOICE}/with-timestamps?output_format=mp3_44100_128",
            data=json.dumps(body).encode(), headers={"xi-api-key": os.environ["ELEVENLABS_API_KEY"], "Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=120) as response:
            cache.write_bytes(response.read())
    data = json.loads(cache.read_text())
    return base64.b64decode(data["audio_base64"]), data["alignment"]


def words(alignment):
    out, cur, start, last = [], "", None, 0
    for ch, a, b in zip(alignment["characters"], alignment["character_start_times_seconds"], alignment["character_end_times_seconds"]):
        if ch.isspace():
            if cur: out.append((cur, start, last))
            cur, start = "", None
            continue
        if start is None: start = a
        cur, last = cur + ch, b
    if cur: out.append((cur, start, last))
    return out


# ---------- shots and camera from the recorded timeline ----------
class Take:
    def __init__(self, timeline, duration):
        self.marks = {m["name"]: m["t"] for m in timeline["marks"]}
        self.clicks, self.links, self.duration = timeline["clicks"], timeline["links"], duration

    def between(self, events, a, b):
        return [e for e in events if self.marks[a] <= e["t"] < self.marks[b]]

    def clicks_like(self, text, a, b):
        return [c for c in self.between(self.clicks, a, b) if text in c["label"]]


def window_for(take, key, dur):
    """One continuous source range per line, close to real time (at most ~2x)."""
    m = take.marks
    if key in ("hook", "cta"):
        a = m["traced"] + 0.5; return a, a + dur
    if key == "intro":
        p = take.clicks_like('value="place"', "racks", "fill")[-1]; b = p["t"] + 1.6; return b - dur * 1.3, b
    if key == "fill":
        s = take.clicks_like("rack-slot", "fill", "panels")[0]
        i = take.clicks_like('value="install"', "fill", "panels")[0]
        return s["t"] - 0.4, i["t"] + 1.2
    if key == "cluster":
        c = take.clicks_like('value="save"', "cluster", "dualface")[0]; b = c["t"] + 1.0; return b - dur * 1.5, b
    if key == "cabling":
        links = take.between(take.links, "cabling", "ports"); return links[0]["t"] - 1.8, links[1]["t"] + 0.6
    if key == "vlan":
        ap = take.clicks_like("APPLY PORT CONFIG", "ports", "cabled")[0]; b = ap["t"] + 0.8; return b - dur * 1.4, b
    if key == "trace":
        return m["traced"] - 0.2, m["traced"] - 0.2 + dur
    raise ValueError(key)


def camera_targets(take, a, b, ratio, key):
    """(output time, focus x, focus y, zoom) for each click or cable inside the source range."""
    out = []
    for e in take.clicks + take.links:
        if not a <= e["t"] < b: continue
        t = (e["t"] - a) * ratio
        if "fromX" in e:  # cable: frame both ends
            dx, dy = abs(e["x"] - e["fromX"]) + 260, abs(e["y"] - e["fromY"]) + 200
            out.append((t, (e["x"] + e["fromX"]) / 2, (e["y"] + e["fromY"]) / 2, max(1.1, min(1.25, 1920 / dx, 1080 / dy))))
        elif e.get("modal"):
            out.append((t, 960, 540, 1.1))  # dialogs are centred
        else:
            out.append((t, e["x"], e["y"], 1.2))
    return out


def camera_path(frames, targets, rest):
    """Critically damped spring toward the next action: eases in, holds, eases back out."""
    cam, vel, path = np.array(rest, float), np.zeros(3), []
    dt, w = 1 / FPS, 2.6
    for f in range(frames):
        t = f * dt
        goal = rest
        for tt, x, y, z in targets:
            if 0 <= tt - t <= 1.2 or 0 <= t - tt <= 1.2:  # lead the action slightly, hold after it
                goal = (x, y, z)
        goal = np.array(goal, float)
        acc = (goal - cam) * w * w - 2 * w * vel
        vel += acc * dt; cam += vel * dt
        path.append(cam.copy())
    return path

# ---------- audio synthesis ----------
SR = 44100


def tone(f, d, decay):
    t = np.arange(int(d * SR)) / SR
    return np.sin(2 * np.pi * f * t) * np.exp(-t * decay)


def layer(*sounds):
    """Sum sounds of different lengths."""
    out = np.zeros(max(len(s) for s in sounds))
    for s in sounds: out[:len(s)] += s
    return out


def synth_music(seconds, drop_at, path):
    """Original 120 BPM loop: quiet build, half-second gap, fuller drop at the trace reveal."""
    n = int(seconds * SR); t = np.arange(n) / SR
    mix = np.zeros((n, 2))
    chords = [(57, 60, 64), (53, 57, 60), (48, 52, 55), (55, 59, 62)]
    hz = lambda m: 440 * 2 ** ((m - 69) / 12)
    pump = np.clip(((t % BEAT) / BEAT) ** 0.5, 0.25, 1)
    after = (t >= drop_at).astype(float)
    bar = 4 * BEAT
    for i in range(int(seconds / bar) + 1):
        root, third, fifth = chords[i % 4]; s0 = int(i * bar * SR); s1 = min(n, int((i + 1) * bar * SR))
        if s0 >= n: break
        tt = t[s0:s1] - t[s0]
        pad = sum(np.sin(2 * np.pi * hz(m) * tt + d) for m in (third, fifth, root + 12) for d in (0, .7))
        mix[s0:s1] += (0.035 * pad * pump[s0:s1])[:, None] * [1, 0.9]
        mix[s0:s1] += (np.tanh(2.5 * np.sin(2 * np.pi * hz(root - 24) * tt)) * 0.16 * pump[s0:s1])[:, None]
        notes = [root + 12, third + 12, fifth + 12, third + 24]
        for k in range(16):
            p0 = s0 + int(k * BEAT / 4 * SR); p1 = min(s1, p0 + int(0.22 * SR))
            if p0 >= s1: break
            pt = t[p0:p1] - t[p0]
            level = 0.03 + 0.04 * after[p0]  # the arpeggio opens up after the drop
            mix[p0:p1] += (np.sign(np.sin(2 * np.pi * hz(notes[k % 4]) * pt)) * np.exp(-pt * 18) * level)[:, None] * ([0.7, 1] if k % 2 else [1, 0.7])
    for k in range(int(seconds / BEAT) + 1):
        s = int(k * BEAT * SR)
        if s >= n: break
        kt = t[s:min(n, s + int(0.3 * SR))] - t[s]
        mix[s:s + len(kt)] += (np.sin(2 * np.pi * (50 + 110 * np.exp(-kt * 30)) * kt) * np.exp(-kt * 9) * 0.55)[:, None]
        h = s + int(BEAT / 2 * SR)
        if h < n:
            ht = np.arange(min(n - h, int(0.05 * SR))) / SR
            mix[h:h + len(ht)] += (np.random.default_rng(k).uniform(-1, 1, len(ht)) * np.exp(-ht * 90) * (0.08 + 0.08 * after[h]))[:, None]
    gap = (t >= drop_at - TRACE_SILENCE) & (t < drop_at)
    mix[gap] = 0
    fade = np.minimum(1, np.minimum(t / 0.3, (seconds - t) / 1.0)).clip(0, 1)
    mix *= fade[:, None]
    write_wav(path, mix / max(1e-9, np.abs(mix).max()) * 0.8)


def synth_sfx(seconds, cuts, clicks, snaps, reveal, path):
    """Whoosh on cuts, tick on clicks, snap when a cable lands, riser and hit on the reveal."""
    n = int(seconds * SR); mix = np.zeros(n); rng = np.random.default_rng(7)
    def put(at, sound):
        s = int(at * SR)
        if 0 <= s < n: mix[s:s + len(sound)] += sound[:n - s]
    for at in cuts:
        d = 0.32; tt = np.arange(int(d * SR)) / SR
        noise = np.convolve(rng.uniform(-1, 1, len(tt)), np.ones(12) / 12, "same")
        put(at - 0.12, noise * np.sin(np.pi * tt / d) ** 2 * 0.35)
    for at in clicks:
        put(at, tone(2600, 0.04, 140) * 0.22 + rng.uniform(-1, 1, int(0.04 * SR)) * np.exp(-np.arange(int(0.04 * SR)) / SR * 300) * 0.12)
    for at in snaps:
        put(at, layer(tone(880, 0.12, 40) * 0.25, tone(1320, 0.1, 50) * 0.15))
    d = TRACE_SILENCE; tt = np.arange(int(d * SR)) / SR
    put(reveal - d, np.sin(2 * np.pi * (300 + 900 * tt / d) * tt) * (tt / d) ** 2 * 0.18)
    put(reveal, layer(tone(55, 0.6, 6) * 0.6, tone(1760, 0.5, 8) * 0.12))
    write_wav(path, np.stack([mix, mix], 1) / max(1e-9, np.abs(mix).max()) * 0.7)


def write_wav(path, stereo):
    with wave.open(str(path), "wb") as w:
        w.setnchannels(2); w.setsampwidth(2); w.setframerate(SR)
        w.writeframes((np.clip(stereo, -1, 1) * 32767).astype("<i2").tobytes())


# ---------- images ----------
CARD_W, CARD_H, CARD_X = 1000, 562, 40  # spreadsheet card
APP_H, WIN_Y = 1000, 400  # the app is shown as a large square window
SPLIT_SHEET_Y, SPLIT_APP_Y, SPLIT_APP_H = 360, 960, 620


def spreadsheet_png(path):
    """The 'before': a cramped, half-maintained rack spreadsheet, card-sized."""
    img = Image.new("RGB", (CARD_W, CARD_H), "#f3f3f3"); d = ImageDraw.Draw(img)
    f = ImageFont.truetype(str(FONT_DIR / "arial.ttf"), 22); fb = ImageFont.truetype(str(FONT_DIR / "arialbd.ttf"), 22)
    d.rectangle([0, 0, CARD_W, 56], fill="#1e7145"); d.text((20, 16), "racks_FINAL_v7 (3).xlsx", font=fb, fill="white")
    cols = [0, 60, 220, 370, 540, 680, CARD_W]
    rows = [["U", "Device", "Port", "Patched to", "VLAN", "Notes"], ["12", "fw-01", "port2", "sw?? 1/0/1", "10,20", "check w/ Tom"],
            ["11", "fw-02", "port2", "sw-02", "", "HA cable??"], ["9", "sw-core-1", "1/1/47", "sw-core-2", "trunk", "stack - old"],
            ["6", "PP-A", "1-6", "PP-B 1-6", "", "rear??"], ["7", "srv-hv-02", "nic1", "#REF!", "#REF!", "TODO update"]]
    y = 66
    for r, row in enumerate(rows):
        for c, text in enumerate(row):
            fill = "#d9ead3" if r == 0 else ("#f4cccc" if "#REF" in text or "?" in text else "white")
            d.rectangle([cols[c], y, cols[c + 1], y + 82], fill=fill, outline="#bdbdbd")
            d.text((cols[c] + 10, y + 28), text, font=fb if r == 0 else f, fill="#c00000" if "#REF" in text else "#222")
        y += 82
    img.save(path)


def background():
    """Dark brand gradient with a faint grid; app cards float on it."""
    h = np.linspace(0, 1, 1920)[:, None, None]
    top, bottom = np.array([7, 16, 18]), np.array([14, 42, 43])
    arr = (top + (bottom - top) * h).repeat(1080, 1)
    arr[::60, :, :] += 6; arr[:, ::60, :] += 6
    return Image.fromarray(arr.clip(0, 255).astype("uint8"))


def card_mask(h=CARD_H):
    mask = Image.new("L", (CARD_W, h), 0)
    ImageDraw.Draw(mask).rounded_rectangle([0, 0, CARD_W - 1, h - 1], 26, fill=255)
    return mask


def with_shadow(bg, cards):
    shadow = Image.new("L", bg.size, 0); d = ImageDraw.Draw(shadow)
    for y, h in cards: d.rounded_rectangle([CARD_X + 10, y + 24, CARD_X + CARD_W - 10, y + h + 30], 30, fill=170)
    shadow = shadow.filter(ImageFilter.GaussianBlur(28))
    out = bg.copy(); out.paste(Image.new("RGB", bg.size, (0, 0, 0)), (0, 0), shadow)
    return out


def cover_png(frame, hook_text, path):
    img = Image.open(frame).convert("RGB"); d = ImageDraw.Draw(img)
    font = ImageFont.truetype(str(FONT_DIR / "seguibl.ttf"), 96)
    y = 200
    for line in hook_text.split("\\N"):
        w = d.textlength(line, font=font)
        d.rectangle([540 - w / 2 - 30, y - 10, 540 + w / 2 + 30, y + 120], fill="#ffd400")
        d.text((540 - w / 2, y), line, font=font, fill="black"); y += 140
    img.save(path)


# ---------- render ----------
def ass_time(x):
    return f"{int(x // 3600)}:{int(x % 3600 // 60):02d}:{x % 60:05.2f}"


def docker_ffmpeg(*args, entry="ffmpeg"):
    return ["docker", "run", "--rm", "-i", "-v", f"{ROOT.as_posix()}:/w", "-w", "/w", "--entrypoint", entry, "linuxserver/ffmpeg", *args]


def render(variant, take):
    hook_text, hook_overlay, split = HOOKS[variant]
    lines = [("hook", hook_text, None)] + BODY
    texts = [l[1] for l in lines]
    plan, cursor, frame_at = [], 0.0, 0
    for i, (key, text, chip) in enumerate(lines):
        mp3, alignment = tts(text, texts[i - 1] if i else None, texts[i + 1] if i + 1 < len(texts) else None)
        audio = OUT / f"{variant}-{key}.mp3"; audio.write_bytes(mp3)
        lead = TRACE_SILENCE if key == "trace" else 0.0
        spoken = alignment["character_end_times_seconds"][-1]
        dur = float(np.ceil((lead + spoken + 0.15) / (BEAT / 2)) * (BEAT / 2))  # cuts land on the beat grid
        end_frame = round((cursor + dur) * FPS)
        frames, start = end_frame - frame_at, frame_at / FPS
        dur = frames / FPS
        a, b = window_for(take, key, dur)
        b = min(b, take.duration - 0.05); ratio = dur / (b - a)
        rest = (1000, 560, 1.0) if key in ("hook", "cta", "trace") else (960, 540, 1.0)
        targets = camera_targets(take, a, b, ratio, key)
        plan.append(dict(key=key, chip=chip, audio=audio, start=start, voice_at=start + lead, dur=dur, frames=frames,
                         words=words(alignment), a=a, b=b, ratio=ratio, targets=targets, path=camera_path(frames, targets, rest)))
        cursor, frame_at = cursor + float(np.ceil((lead + spoken + 0.15) / (BEAT / 2)) * (BEAT / 2)), end_frame
    total = frame_at / FPS; total_frames = sum(p["frames"] for p in plan)
    drop_at = next(p["start"] for p in plan if p["key"] == "trace") + TRACE_SILENCE

    # stage 1: decode the source ranges at a fixed working size; stage 2: encode with captions and audio
    work_w, work_h = 2000, 1125
    def decode_shot(p):
        return subprocess.Popen(docker_ffmpeg(
            "-v", "error", "-ss", f"{p['a']:.3f}", "-to", f"{p['b']:.3f}", "-i", "/w/.quality-data/readme-video/usage.webm",
            "-vf", f"setpts=PTS*{p['ratio']:.5f},fps={FPS},scale={work_w}:{work_h}:flags=lanczos,"
                   f"tpad=stop=-1:stop_mode=clone,trim=end_frame={p['frames']}",
            "-f", "rawvideo", "-pix_fmt", "rgb24", "-"), stdout=subprocess.PIPE, env={**os.environ, "MSYS_NO_PATHCONV": "1"})

    ass = OUT / f"{variant}.ass"; write_captions(ass, plan, total, hook_overlay, split)
    music, sfx = OUT / f"{variant}-music.wav", OUT / f"{variant}-sfx.wav"
    synth_music(total, drop_at, music)
    clicks_out = [p["start"] + t for p in plan for t, *_ in p["targets"]]
    snaps_out = [p["start"] + (l["t"] - p["a"]) * p["ratio"] for p in plan for l in take.links if p["a"] <= l["t"] < p["b"]]
    synth_sfx(total, [p["start"] for p in plan[1:]], clicks_out, snaps_out, drop_at, sfx)

    inputs = ["-f", "rawvideo", "-pix_fmt", "rgb24", "-s", "1080x1920", "-r", str(FPS), "-i", "-"]
    audio_graph = []
    for k, p in enumerate(plan):
        inputs += ["-i", f"/w/.quality-data/tiktok/{p['audio'].name}"]
        ms = int(p["voice_at"] * 1000)
        audio_graph.append(f"[{k + 1}:a]adelay={ms}|{ms},aresample={SR},aformat=channel_layouts=stereo[a{k}]")
    mi, si = len(plan) + 1, len(plan) + 2
    inputs += ["-i", f"/w/.quality-data/tiktok/{music.name}", "-i", f"/w/.quality-data/tiktok/{sfx.name}"]
    audio_graph += ["".join(f"[a{k}]" for k in range(len(plan))) + f"amix=inputs={len(plan)}:normalize=0,volume=1.6,asplit=2[voice][key]",
                    f"[{mi}:a]volume=0.5[bed];[bed][key]sidechaincompress=threshold=0.03:ratio=6:attack=15:release=350[ducked]",
                    f"[{si}:a]volume=0.55[fx]",
                    "[voice][ducked][fx]amix=inputs=3:normalize=0,alimiter=limit=0.95,loudnorm=I=-14:TP=-1.5:LRA=9[aout]",
                    f"[0:v]subtitles=/w/.quality-data/tiktok/{ass.name}:fontsdir=/w/.quality-data/tiktok/fonts[vout]"]
    (OUT / f"{variant}-encode.txt").write_text(";\n".join(audio_graph))
    out = OUT / f"wiredraft-tiktok-{variant}.mp4"
    encode = subprocess.Popen(docker_ffmpeg("-v", "error", "-y", *inputs, "-/filter_complex", f"/w/.quality-data/tiktok/{variant}-encode.txt",
                                            "-map", "[vout]", "-map", "[aout]", "-c:v", "libx264", "-preset", "slow", "-crf", "18",
                                            "-pix_fmt", "yuv420p", "-profile:v", "high", "-c:a", "aac", "-b:a", "192k",
                                            "-movflags", "+faststart", "-t", f"{total:.3f}", f"/w/.quality-data/tiktok/{out.name}"),
                              stdin=subprocess.PIPE, env={**os.environ, "MSYS_NO_PATHCONV": "1"})

    spreadsheet = OUT / "spreadsheet.png"; spreadsheet_png(spreadsheet)
    sheet = Image.open(spreadsheet).convert("RGB"); mask = card_mask()
    bg_normal = with_shadow(background(), [(WIN_Y, APP_H)])
    bg_split = with_shadow(background(), [(SPLIT_SHEET_Y, CARD_H), (SPLIT_APP_Y, SPLIT_APP_H)])
    app_mask, split_mask = card_mask(APP_H), card_mask(SPLIT_APP_H)
    size = work_w * work_h * 3; scale = work_w / 1920
    for p in plan:
        hook_split = p["key"] == "hook" and split
        decode = decode_shot(p)
        for f in range(p["frames"]):
            raw = decode.stdout.read(size)
            if len(raw) < size: raise RuntimeError("decoder ended early")
            src = Image.frombuffer("RGB", (work_w, work_h), raw)
            cx, cy, z = p["path"][f]
            card_h = SPLIT_APP_H if hook_split else APP_H
            h = work_h / z; w = h * CARD_W / card_h  # crop matches the card's shape
            x = min(max(cx * scale - w / 2, 0), work_w - w); y = min(max(cy * scale - h / 2, 0), work_h - h)
            win = src.resize((CARD_W, card_h), Image.BICUBIC, box=(x, y, x + w, y + h))
            frame = (bg_split if hook_split else bg_normal).copy()
            if p["key"] == "trace" and f < 0.45 * FPS:  # the trace reveal fades up from black
                win = Image.blend(Image.new("RGB", win.size), win, 0.35 + 0.65 * f / (0.45 * FPS))
            frame.paste(win, (CARD_X, SPLIT_APP_Y if hook_split else WIN_Y), split_mask if hook_split else app_mask)
            if hook_split: frame.paste(sheet, (CARD_X, SPLIT_SHEET_Y), mask)
            encode.stdin.write(frame.tobytes())
        decode.stdout.close()
        if decode.wait(): raise RuntimeError("ffmpeg decode failed")
    encode.stdin.close()
    if encode.wait(): raise RuntimeError("ffmpeg encode failed")

    frame = OUT / f"{variant}-frame.png"
    trace = next(p for p in plan if p["key"] == "trace")
    subprocess.run(docker_ffmpeg("-v", "error", "-y", "-ss", f"{trace['start'] + trace['dur'] * 0.85:.2f}", "-i",
                                 f"/w/.quality-data/tiktok/{out.name}", "-frames:v", "1", f"/w/.quality-data/tiktok/{frame.name}"),
                   check=True, env={**os.environ, "MSYS_NO_PATHCONV": "1"})
    cover_png(frame, hook_overlay, OUT / f"wiredraft-tiktok-{variant}-cover.png")
    print(f"{out}  {total:.1f}s, {total_frames} frames")


def write_captions(ass, plan, total, hook_overlay, split):
    """Three-word chunks with the spoken word highlighted, below the app card and inside TikTok's safe zone."""
    events = []
    for p in plan:
        low = p["key"] == "hook" and split
        for j, (word, w0, _) in enumerate(p["words"]):
            c0 = j - j % 3
            text = " ".join(f"{{\\c{ACCENT}}}{w}{{\\c&HFFFFFF&}}" if k == j else w for k, (w, _, _) in enumerate(p["words"][c0:c0 + 3], c0))
            events.append([p["voice_at"] + w0, ("{\\pos(540,1660)}" if low else "") + text])
    lines = []
    for k, (start, text) in enumerate(events):
        end = events[k + 1][0] if k + 1 < len(events) else total
        lines.append(f"Dialogue: 0,{ass_time(start)},{ass_time(min(end, start + 1.6))},Word,,0,0,0,,{text}")
    hook_end = plan[1]["start"]
    extra = [f"Dialogue: 2,{ass_time(0)},{ass_time(hook_end)},Hook,,0,0,0,,{{\\fad(60,120)}}{hook_overlay}"]
    if split:
        extra += [f"Dialogue: 2,{ass_time(0)},{ass_time(hook_end)},Tag,,0,0,0,,{{\\pos(60,{SPLIT_SHEET_Y + 14})}}BEFORE",
                  f"Dialogue: 2,{ass_time(0)},{ass_time(hook_end)},TagGood,,0,0,0,,{{\\pos(60,{SPLIT_APP_Y + 14})}}AFTER"]
    cta = plan[-1]["start"]
    extra += [f"Dialogue: 1,{ass_time(0)},{ass_time(hook_end)},Link,,0,0,0,,{{\\pos(540,1770)}}{LINK}",  # below the hook layout
              f"Dialogue: 1,{ass_time(hook_end)},{ass_time(cta)},Link,,0,0,0,,{LINK}",
              f"Dialogue: 3,{ass_time(cta)},{ass_time(total)},LinkBig,,0,0,0,,{{\\fad(150,0)}}{LINK}"]
    extra += [f"Dialogue: 1,{ass_time(p['start'] + 0.05)},{ass_time(p['start'] + p['dur'])},Chip,,0,0,0,,{{\\fad(120,80)}}{p['chip']}"
              for p in plan if p["chip"]]
    ass.write_text("\n".join([
        "[Script Info]", "ScriptType: v4.00+", "PlayResX: 1080", "PlayResY: 1920", "WrapStyle: 2", "",
        "[V4+ Styles]",
        "Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding",
        f"Style: Word,Segoe UI Black,80,&H00FFFFFF,&H00FFFFFF,&H00000000,&H96000000,-1,0,0,0,100,100,0,0,1,6,3,8,70,180,{WIN_Y + APP_H + 60},1",
        "Style: Hook,Segoe UI Black,84,&H00000000,&H00000000,&H0000D4FF,&H0000D4FF,-1,0,0,0,100,100,0,0,3,20,0,8,70,180,110,1",
        f"Style: Chip,Segoe UI Black,44,&H00000000,&H00000000,&H00C8D942,&H00C8D942,-1,0,0,0,100,100,2,0,3,14,0,7,{CARD_X + 14},180,{WIN_Y - 150},1",
        f"Style: Link,Segoe UI Black,40,&H00C8D942,&H00C8D942,&H00000000,&H00000000,-1,0,0,0,100,100,1,0,1,3,0,8,70,70,{WIN_Y - 75},1",
        "Style: LinkBig,Segoe UI Black,58,&H00000000,&H00000000,&H00C8D942,&H00C8D942,-1,0,0,0,100,100,0,0,3,18,0,8,60,60,150,1",
        "Style: Tag,Segoe UI Black,40,&H00FFFFFF,&H00FFFFFF,&H002020D0,&H002020D0,-1,0,0,0,100,100,2,0,3,10,0,7,0,0,0,1",
        "Style: TagGood,Segoe UI Black,40,&H00000000,&H00000000,&H00C8D942,&H00C8D942,-1,0,0,0,100,100,2,0,3,10,0,7,0,0,0,1",
        "", "[Events]", "Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text",
        *extra, *lines]), encoding="utf-8")


POST = """WireDraft: plan racks, cable ports, and trace VLAN paths in your browser. Free, open source, self-hosted.

https://github.com/arumes31/wiredraft

#networking #homelab #sysadmin #networkengineer #itsupport #datacenter #selfhosted #opensource
"""


def main():
    (OUT / "tts").mkdir(parents=True, exist_ok=True)
    fonts = OUT / "fonts"; fonts.mkdir(exist_ok=True)
    shutil.copy(FONT_DIR / "seguibl.ttf", fonts / "seguibl.ttf")
    probe = subprocess.run(docker_ffmpeg("-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0",
                                         "/w/.quality-data/readme-video/usage.webm", entry="ffprobe"),
                           capture_output=True, text=True, check=True, env={**os.environ, "MSYS_NO_PATHCONV": "1"})
    take = Take(json.loads((REC / "timeline.json").read_text()), float(probe.stdout))
    for variant in os.environ.get("VARIANTS", ",".join(HOOKS)).split(","):
        render(variant, take)
    (OUT / "post.txt").write_text(POST, encoding="utf-8")


if __name__ == "__main__":
    main()
