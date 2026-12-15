"""Build vertical 1080x1920 TikTok cuts of the WireDraft walkthrough.

1. Record a 4K take with its timeline (clicks, cables, step marks):
       MEDIA_SCALE=2 node scripts/readme-media.mjs
2. Render the variants (narration from ElevenLabs, music and effects synthesised here,
   ffmpeg in the linuxserver/ffmpeg Docker image):
       ELEVENLABS_API_KEY=... python scripts/tiktok-video.py
Output in .quality-data/tiktok/: one MP4 per hook variant, a cover image, and post text.
Narration and captions name no hardware vendors; catalog text is blurred during the take.
"""
import base64, hashlib, json, os, shutil, subprocess, urllib.request, wave
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFont

ROOT = Path(__file__).resolve().parent.parent
REC = ROOT / ".quality-data/readme-video"
OUT = ROOT / ".quality-data/tiktok"
VOICE = "nPczCjzI2devNBz1zQrb"  # ElevenLabs premade "Brian"
VOICE_SETTINGS = {"stability": 0.3, "similarity_boost": 0.8, "style": 0.55, "use_speaker_boost": True, "speed": 1.07}
SRC_W, SRC_H, SCALE = 3840, 2160, 2  # recording pixels; CSS px * SCALE
FPS, BPM = 30, 120
BEAT = 60 / BPM
ACCENT = "&HC8D942&"  # #42d9c8, ASS colours are BGR
FONT_DIR = Path("C:/Windows/Fonts")

HOOKS = {
    "excel": ("Still documenting your server racks in a spreadsheet?", "STILL USING EXCEL\\NFOR YOUR RACKS?", True),
    "lying": ("Your network documentation is probably lying to you.", "YOUR NETWORK DOCS\\NARE LYING TO YOU", False),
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


# ---------- shots from the recorded timeline ----------
class Take:
    def __init__(self, timeline):
        self.marks = {m["name"]: m["t"] for m in timeline["marks"]}
        self.clicks, self.links = timeline["clicks"], timeline["links"]

    def between(self, events, a, b):
        return [e for e in events if self.marks[a] <= e["t"] < self.marks[b]]

    def clicks_like(self, text, a, b):
        return [c for c in self.between(self.clicks, a, b) if text in c["label"]]


def clip(a, b, fx=960, fy=540, zoom=1.0, fade=False):
    return dict(a=a, b=b, fx=fx, fy=fy, zoom=zoom, fade=fade)


def shots_for(take, line):
    m = take.marks
    wide = clip(m["traced"] + 0.6, m["traced"] + 2.4, fx=1000)
    if line == "hook" or line == "cta":
        return [wide]  # the closing shot repeats the opening frame so the loop is seamless
    if line == "intro":
        create = take.clicks_like('value="create"', "map", "racks")[0]
        place = take.clicks_like('value="place"', "racks", "fill")[-1]
        return [clip(create["t"] - 1.0, create["t"] + 0.4), clip(place["t"] - 0.2, place["t"] + 1.4, fx=place["x"])]
    if line == "fill":
        slots = take.clicks_like("rack-slot", "fill", "panels")
        installs = take.clicks_like('value="install"', "fill", "panels")
        out = []
        for slot, install in list(zip(slots, installs))[:3]:
            out.append(clip(slot["t"] - 0.2, slot["t"] + 0.5, fx=slot["x"], fy=slot["y"], zoom=1.25))
            out.append(clip(install["t"] - 0.1, install["t"] + 0.9, fx=slot["x"], fy=slot["y"], zoom=1.25))
        return out
    if line == "cluster":
        saves = take.clicks_like('value="save"', "cluster", "dualface")
        return [clip(s["t"] - 1.1, s["t"] + 0.6) for s in saves[:2]]
    if line == "cabling":
        links = take.between(take.links, "cabling", "ports")
        panel = take.clicks_like("create-patch-map-button", "panelmap", "servercables")
        picks = [links[0], links[3], *panel, links[-1]]
        out = []
        for e in picks:
            if "label" in e:
                out.append(clip(e["t"] - 0.9, e["t"] + 0.8))
            else:
                out.append(clip(e["t"] - 1.2, e["t"] + 0.35, fx=(e["x"] + e["fromX"]) / 2, fy=(e["y"] + e["fromY"]) / 2, zoom=1.4))
        return out
    if line == "vlan":
        applies = take.clicks_like("APPLY PORT CONFIG", "ports", "cabled")
        return [clip(a["t"] - 0.8, a["t"] + 0.6, fx=a["x"] - 180, fy=a["y"] - 250, zoom=1.2) for a in applies[:2]]
    if line == "trace":
        return [clip(m["traced"] - 0.1, m["traced"] + 2.4, fx=1000, fade=True)]
    raise ValueError(line)


def crop_box(c, width_px=1215, height_px=2160):
    w, h = width_px / c["zoom"], height_px / c["zoom"]
    x = min(max(c["fx"] * SCALE - w / 2, 0), SRC_W - w)
    y = min(max(c["fy"] * SCALE - h / 2, 0), SRC_H - h)
    return int(w) // 2 * 2, int(h) // 2 * 2, int(x), int(y)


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
def spreadsheet_png(path):
    """The 'before': a cramped, half-maintained rack spreadsheet."""
    img = Image.new("RGB", (1080, 960), "#f3f3f3"); d = ImageDraw.Draw(img)
    f = ImageFont.truetype(str(FONT_DIR / "arial.ttf"), 26); fb = ImageFont.truetype(str(FONT_DIR / "arialbd.ttf"), 26)
    d.rectangle([0, 0, 1080, 70], fill="#1e7145"); d.text((24, 20), "racks_FINAL_v7 (3).xlsx", font=fb, fill="white")
    cols = [0, 70, 250, 420, 600, 780, 1080]
    heads = ["U", "Device", "Port", "Patched to", "VLAN", "Notes"]
    rows = [["12", "fw-01", "port2", "sw?? 1/0/1", "10,20", "check w/ Tom"], ["11", "fw-02", "port2", "sw-02", "", "HA cable??"],
            ["9", "sw-core-1", "1/1/47", "sw-core-2", "trunk", "stack - old"], ["8", "sw-core-2", "", "", "1", ""],
            ["6", "PP-A", "1-6", "PP-B 1-6", "", "rear??"], ["", "srv-hv-01", "nic1", "PP-B 1", "20", "moved 2023"],
            ["7", "srv-hv-02", "nic1", "#REF!", "#REF!", ""], ["", "", "", "", "", "TODO update"]]
    y = 90
    for r, row in enumerate([heads] + rows):
        for c, text in enumerate(row):
            fill = "#d9ead3" if r == 0 else ("#f4cccc" if "#REF" in text or "?" in text else "white")
            d.rectangle([cols[c], y, cols[c + 1], y + 86], fill=fill, outline="#bdbdbd")
            d.text((cols[c] + 12, y + 28), text, font=fb if r == 0 else f, fill="#c00000" if "#REF" in text else "#222")
        y += 86
    img.save(path)


def cover_png(frame, hook_text, path):
    img = Image.open(frame).convert("RGB"); d = ImageDraw.Draw(img)
    font = ImageFont.truetype(str(FONT_DIR / "seguibl.ttf"), 96)
    lines = hook_text.split("\\N"); y = 300
    for line in lines:
        w = d.textlength(line, font=font)
        d.rectangle([540 - w / 2 - 30, y - 10, 540 + w / 2 + 30, y + 120], fill="#ffd400")
        d.text((540 - w / 2, y), line, font=font, fill="black"); y += 140
    img.save(path)


# ---------- render ----------
def ass_time(x):
    return f"{int(x // 3600)}:{int(x % 3600 // 60):02d}:{x % 60:05.2f}"


def render(variant, take):
    hook_text, hook_overlay, split = HOOKS[variant]
    lines = [("hook", hook_text, None)] + BODY
    texts = [l[1] for l in lines]
    plan, cursor = [], 0.0
    for i, (key, text, chip) in enumerate(lines):
        mp3, alignment = tts(text, texts[i - 1] if i else None, texts[i + 1] if i + 1 < len(texts) else None)
        audio = OUT / f"{variant}-{key}.mp3"; audio.write_bytes(mp3)
        lead = TRACE_SILENCE if key == "trace" else 0.0
        spoken = alignment["character_end_times_seconds"][-1]
        dur = np.ceil((lead + spoken + 0.15) / (BEAT / 2)) * (BEAT / 2)  # every cut lands on the beat grid
        plan.append(dict(key=key, text=text, chip=chip, audio=audio, start=cursor, voice_at=cursor + lead,
                         dur=float(dur), words=words(alignment), clips=shots_for(take, key)))
        cursor += float(dur)
    total = cursor
    drop_at = next(p["start"] for p in plan if p["key"] == "trace") + TRACE_SILENCE

    # video clips, output timing, and event times for sound effects
    filters, clip_labels, clicks_out, snaps_out, n = [], [], [], [], 0
    spreadsheet = OUT / "spreadsheet.png"; spreadsheet_png(spreadsheet)
    for p in plan:
        src_total = sum(c["b"] - c["a"] for c in p["clips"]); o = p["start"]
        for c in p["clips"]:
            alloc = p["dur"] * (c["b"] - c["a"]) / src_total; ratio = alloc / (c["b"] - c["a"])
            for e in take.clicks + take.links:
                if c["a"] <= e["t"] < c["b"]:
                    (snaps_out if "fromX" in e else clicks_out).append(o + (e["t"] - c["a"]) * ratio)
            trim = f"[0:v]trim={c['a']:.3f}:{c['b']:.3f},setpts=(PTS-STARTPTS)*{ratio:.5f},fps={FPS}"
            if p["key"] == "hook" and split:
                w, h, x, y = crop_box(dict(c, zoom=1.0), 2430, 2160)
                filters.append(f"{trim},crop={w}:{h}:{x}:{y},scale=1080:960:flags=lanczos[after{n}]")
                filters.append(f"[1:v]loop=-1:1:0,trim=0:{alloc:.3f},fps={FPS},setsar=1[before{n}]")
                filters.append(f"[before{n}][after{n}]vstack,setsar=1[c{n}]")
            else:
                w, h, x, y = crop_box(c)
                fade = ",fade=t=in:st=0:d=0.45" if c["fade"] else ""
                filters.append(f"{trim},crop={w}:{h}:{x}:{y},scale=1080:1920:flags=lanczos,setsar=1{fade}[c{n}]")
            clip_labels.append(f"[c{n}]"); n += 1; o += alloc
    filters.append("".join(clip_labels) + f"concat=n={n}:v=1:a=0[cat]")
    ass = OUT / f"{variant}.ass"
    filters.append(f"[cat]subtitles=/w/.quality-data/tiktok/{ass.name}:fontsdir=/w/.quality-data/tiktok/fonts[vout]")

    # captions: three-word chunks, current word highlighted, kept inside TikTok's safe zone
    events = []
    for p in plan:
        ws = p["words"]
        for j, (word, w0, _) in enumerate(ws):
            c0 = j - j % 3
            text = " ".join(f"{{\\c{ACCENT}}}{w}{{\\c&HFFFFFF&}}" if k == j else w for k, (w, _, _) in enumerate(ws[c0:c0 + 3], c0))
            events.append([p["voice_at"] + w0, text])
    caption_lines = []
    for k, (start, text) in enumerate(events):
        end = events[k + 1][0] if k + 1 < len(events) else total
        caption_lines.append(f"Dialogue: 0,{ass_time(start)},{ass_time(min(end, start + 1.6))},Word,,0,0,0,,{text}")
    hook_end = plan[1]["start"]
    extra = [f"Dialogue: 2,{ass_time(0)},{ass_time(hook_end)},Hook,,0,0,0,,{{\\fad(60,120)}}{hook_overlay}"]
    if split:
        extra += [f"Dialogue: 2,{ass_time(0)},{ass_time(hook_end)},Tag,,0,0,0,,{{\\pos(60,790)}}BEFORE",
                  f"Dialogue: 2,{ass_time(0)},{ass_time(hook_end)},TagGood,,0,0,0,,{{\\pos(60,1750)}}AFTER"]
    extra += [f"Dialogue: 1,{ass_time(p['start'] + 0.05)},{ass_time(p['start'] + p['dur'])},Chip,,0,0,0,,{{\\fad(80,80)}}{p['chip']}"
              for p in plan if p["chip"]]
    ass.write_text("\n".join([
        "[Script Info]", "ScriptType: v4.00+", "PlayResX: 1080", "PlayResY: 1920", "WrapStyle: 2", "",
        "[V4+ Styles]",
        "Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding",
        # captions sit above TikTok's bottom caption bar and clear of the right-hand buttons
        "Style: Word,Segoe UI Black,84,&H00FFFFFF,&H00FFFFFF,&H00000000,&H96000000,-1,0,0,0,100,100,0,0,1,7,3,2,70,180,640,1",
        "Style: Hook,Segoe UI Black,88,&H00000000,&H00000000,&H0000D4FF,&H0000D4FF,-1,0,0,0,100,100,0,0,3,22,0,8,70,180,250,1",
        "Style: Chip,Segoe UI Black,46,&H00000000,&H00000000,&H00C8D942,&H00C8D942,-1,0,0,0,100,100,2,0,3,14,0,7,70,180,300,1",
        "Style: Tag,Segoe UI Black,44,&H00FFFFFF,&H00FFFFFF,&H002020D0,&H002020D0,-1,0,0,0,100,100,2,0,3,12,0,1,0,0,0,1",
        "Style: TagGood,Segoe UI Black,44,&H00000000,&H00000000,&H00C8D942,&H00C8D942,-1,0,0,0,100,100,2,0,3,12,0,1,0,0,0,1",
        "", "[Events]", "Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text",
        *extra, *caption_lines]), encoding="utf-8")

    music, sfx = OUT / f"{variant}-music.wav", OUT / f"{variant}-sfx.wav"
    synth_music(total, drop_at, music)
    synth_sfx(total, [p["start"] for p in plan[1:]], clicks_out, snaps_out, drop_at, sfx)

    inputs = ["-i", "/w/.quality-data/readme-video/usage.webm", "-i", f"/w/.quality-data/tiktok/{spreadsheet.name}"]
    for k, p in enumerate(plan):
        inputs += ["-i", f"/w/.quality-data/tiktok/{p['audio'].name}"]
        ms = int(p["voice_at"] * 1000)
        filters.append(f"[{k + 2}:a]adelay={ms}|{ms},aresample={SR},aformat=channel_layouts=stereo[a{k}]")
    mi, si = len(plan) + 2, len(plan) + 3
    inputs += ["-i", f"/w/.quality-data/tiktok/{music.name}", "-i", f"/w/.quality-data/tiktok/{sfx.name}"]
    filters.append("".join(f"[a{k}]" for k in range(len(plan))) + f"amix=inputs={len(plan)}:normalize=0,volume=1.6,asplit=2[voice][key]")
    filters.append(f"[{mi}:a]volume=0.5[bed];[bed][key]sidechaincompress=threshold=0.03:ratio=6:attack=15:release=350[ducked]")
    filters.append(f"[{si}:a]volume=0.55[fx]")
    filters.append("[voice][ducked][fx]amix=inputs=3:normalize=0,alimiter=limit=0.95,loudnorm=I=-14:TP=-1.5:LRA=9[aout]")
    script = OUT / f"{variant}-filter.txt"; script.write_text(";\n".join(filters))
    out = OUT / f"wiredraft-tiktok-{variant}.mp4"
    subprocess.run(["docker", "run", "--rm", "-v", f"{ROOT.as_posix()}:/w", "-w", "/w", "linuxserver/ffmpeg", "-v", "error", "-y",
                    *inputs, "-/filter_complex", f"/w/.quality-data/tiktok/{script.name}", "-map", "[vout]", "-map", "[aout]",
                    "-c:v", "libx264", "-preset", "slow", "-crf", "19", "-pix_fmt", "yuv420p", "-profile:v", "high",
                    "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", "-t", f"{total:.2f}", f"/w/.quality-data/tiktok/{out.name}"],
                   check=True, env={**os.environ, "MSYS_NO_PATHCONV": "1"})
    # cover: the trace frame with the hook text
    frame = OUT / f"{variant}-frame.png"
    trace_mid = next(p for p in plan if p["key"] == "trace"); at = trace_mid["start"] + trace_mid["dur"] * 0.8
    subprocess.run(["docker", "run", "--rm", "-v", f"{ROOT.as_posix()}:/w", "-w", "/w", "--entrypoint", "ffmpeg", "linuxserver/ffmpeg",
                    "-v", "error", "-y", "-ss", f"{at:.2f}", "-i", f"/w/.quality-data/tiktok/{out.name}", "-frames:v", "1",
                    f"/w/.quality-data/tiktok/{frame.name}"], check=True, env={**os.environ, "MSYS_NO_PATHCONV": "1"})
    cover_png(frame, hook_overlay, OUT / f"wiredraft-tiktok-{variant}-cover.png")
    print(f"{out}  {total:.1f}s")


POST = """WireDraft: plan racks, cable ports, and trace VLAN paths in your browser. Free, open source, self-hosted.

Search "WireDraft" on GitHub.

#networking #homelab #sysadmin #networkengineer #itsupport #datacenter #selfhosted #opensource
"""


def main():
    (OUT / "tts").mkdir(parents=True, exist_ok=True)
    fonts = OUT / "fonts"; fonts.mkdir(exist_ok=True)
    shutil.copy(FONT_DIR / "seguibl.ttf", fonts / "seguibl.ttf")
    take = Take(json.loads((REC / "timeline.json").read_text()))
    for variant in os.environ.get("VARIANTS", ",".join(HOOKS)).split(","):
        render(variant, take)
    (OUT / "post.txt").write_text(POST, encoding="utf-8")


if __name__ == "__main__":
    main()
