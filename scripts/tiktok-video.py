"""Build a vertical 1080x1920 TikTok cut of the WireDraft walkthrough.

Inputs: a 4K recording and timeline from
    MEDIA_SCALE=2 node scripts/readme-media.mjs
Narration comes from ElevenLabs (ELEVENLABS_API_KEY), music is synthesised here,
and ffmpeg (Docker image linuxserver/ffmpeg) renders crop, captions and mix:
    ELEVENLABS_API_KEY=... python scripts/tiktok-video.py
Output: .quality-data/tiktok/wiredraft-tiktok.mp4
"""
import base64, hashlib, json, os, shutil, subprocess, urllib.request, wave
from pathlib import Path

import numpy as np

ROOT = Path(__file__).resolve().parent.parent
REC = ROOT / ".quality-data/readme-video"
OUT = ROOT / ".quality-data/tiktok"
VOICE = "nPczCjzI2devNBz1zQrb"  # ElevenLabs premade "Brian": warm, conversational narration
SRC_W, SRC_H, SCALE = 3840, 2160, 2  # recording pixels; CSS px * SCALE
CROP_W = 1215  # 9:16 at full source height
ACCENT = "&HC8D942&"  # #42d9c8 in ASS BGR order

# (narration, source start mark/second, source end, fixed focus x in CSS px or None to follow the pointer)
SHOTS = [
    ("Still documenting your server racks in a spreadsheet?", ("traced", 0.8), ("workspace", 0), 1000),
    ("This is WireDraft. A free, self-hosted rack planner that runs right in your browser.", ("signin", 0.3), ("racks", 0), None),
    ("Add a rack, right-click any slot, and drop in real hardware. FortiGates, Aruba switches, Dell servers.", ("racks", 0), ("fill", 30), None),
    ("Patch panels too.", ("panels", 0), ("vlans", 0), None),
    ("Pair your firewalls for high availability, and stack your core switches.", ("cluster", 0), ("dualface", 0), None),
    ("Then cable it all up, straight through the patch panels.", ("cabling", 0), ("ports", 0), None),
    ("Set the VLAN on every port,", ("ports", 0), ("cabled", 0), None),
    ("and trace any path, in one click.", ("trace", 0), ("workspace", 0), None),
    ("It's free and open source. Search WireDraft on GitHub.", ("traced", 0.8), ("end", 0), 760),
]
HOOK_TEXT = "STILL USING EXCEL\\NFOR YOUR RACKS?"
GAP = 0.18  # seconds of breath between lines


def tts(text, prev_text, next_text):
    """Return (mp3 bytes, alignment); cached so re-renders do not spend credits."""
    key = os.environ["ELEVENLABS_API_KEY"]
    body = {"text": text, "model_id": "eleven_multilingual_v2", "previous_text": prev_text, "next_text": next_text,
            "voice_settings": {"stability": 0.4, "similarity_boost": 0.8, "style": 0.35, "use_speaker_boost": True}}
    cache = OUT / "tts" / (hashlib.sha256(json.dumps(body, sort_keys=True).encode()).hexdigest()[:16] + ".json")
    if not cache.exists():
        req = urllib.request.Request(
            f"https://api.elevenlabs.io/v1/text-to-speech/{VOICE}/with-timestamps?output_format=mp3_44100_128",
            data=json.dumps(body).encode(), headers={"xi-api-key": key, "Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=120) as response:
            cache.write_bytes(response.read())
    data = json.loads(cache.read_text())
    return base64.b64decode(data["audio_base64"]), data["alignment"]


def words(alignment):
    """Group character timings into (word, start, end)."""
    out, cur, start = [], "", None
    for ch, a, b in zip(alignment["characters"], alignment["character_start_times_seconds"], alignment["character_end_times_seconds"]):
        if ch.isspace():
            if cur: out.append((cur, start, last))
            cur, start = "", None
            continue
        if start is None: start = a
        cur, last = cur + ch, b
    if cur: out.append((cur, start, last))
    return out


def synth_music(seconds, path, bpm=118, sr=44100):
    """Original four-chord electronic loop: kick, hats, sub bass, pluck arpeggio, pumping pad."""
    n = int(seconds * sr); t = np.arange(n) / sr; beat = 60 / bpm
    mix = np.zeros((n, 2))
    chords = [(57, 60, 64), (53, 57, 60), (48, 52, 55), (55, 59, 62)]  # Am F C G
    hz = lambda m: 440 * 2 ** ((m - 69) / 12)
    pump = np.clip(((t % beat) / beat) ** 0.5, 0.25, 1)  # sidechain feel
    bar = 4 * beat
    for i in range(int(seconds / bar) + 1):
        root, third, fifth = chords[i % 4]; s0 = int(i * bar * sr); s1 = min(n, int((i + 1) * bar * sr))
        if s0 >= n: break
        tt = t[s0:s1] - t[s0]
        pad = sum(np.sin(2 * np.pi * hz(m) * tt + d) for m in (third, fifth, root + 12) for d in (0, .7))
        mix[s0:s1] += (0.035 * pad * pump[s0:s1])[:, None] * [1, 0.9]
        bass = np.tanh(2.5 * np.sin(2 * np.pi * hz(root - 24) * tt)) * 0.16
        mix[s0:s1] += (bass * pump[s0:s1])[:, None]
        notes = [root + 12, third + 12, fifth + 12, third + 24]
        for k in range(16):  # sixteenth-note pluck arpeggio
            p0 = s0 + int(k * beat / 4 * sr); p1 = min(s1, p0 + int(0.22 * sr))
            if p0 >= s1: break
            pt = t[p0:p1] - t[p0]
            pl = np.sign(np.sin(2 * np.pi * hz(notes[k % 4]) * pt)) * np.exp(-pt * 18) * 0.05
            mix[p0:p1] += pl[:, None] * ([0.7, 1] if k % 2 else [1, 0.7])
    for k in range(int(seconds / beat) + 1):
        s = int(k * beat * sr)
        if s >= n: break
        kt = t[s:min(n, s + int(0.3 * sr))] - t[s]
        kick = np.sin(2 * np.pi * (50 + 110 * np.exp(-kt * 30)) * kt) * np.exp(-kt * 9) * 0.55
        mix[s:s + len(kt)] += kick[:, None]
        h = s + int(beat / 2 * sr); ht = np.arange(min(n - h, int(0.05 * sr))) / sr if h < n else np.array([])
        if len(ht):
            mix[h:h + len(ht)] += (np.random.default_rng(k).uniform(-1, 1, len(ht)) * np.exp(-ht * 90) * 0.12)[:, None]
    fade = np.minimum(1, np.minimum(t / 0.4, (seconds - t) / 1.2)).clip(0, 1)
    mix *= fade[:, None]; mix /= max(1e-9, np.abs(mix).max()) / 0.8
    with wave.open(str(path), "wb") as w:
        w.setnchannels(2); w.setsampwidth(2); w.setframerate(sr)
        w.writeframes((mix * 32767).astype("<i2").tobytes())


def ass_time(x):
    return f"{int(x // 3600)}:{int(x % 3600 // 60):02d}:{x % 60:05.2f}"


def crop_expr(samples):
    """Piecewise-linear ffmpeg expression for crop x over output time t."""
    if len(samples) == 1: return str(samples[0][1])
    expr = str(samples[-1][1])
    for (t0, x0), (t1, x1) in reversed(list(zip(samples, samples[1:]))):
        span = max(t1 - t0, 1e-3)
        expr = f"if(lt(t,{t1:.3f}),{x0:.0f}+({x1 - x0:.0f})*(t-{t0:.3f})/{span:.3f},{expr})"
    return f"if(lt(t,{samples[0][0]:.3f}),{samples[0][1]:.0f},{expr})"


def main():
    (OUT / "tts").mkdir(parents=True, exist_ok=True)
    timeline = json.loads((REC / "timeline.json").read_text())
    marks = {m["name"]: m["t"] for m in timeline["marks"]}
    at = lambda ref: marks[ref[0]] + ref[1]

    segments, events, cursor = [], [], 0.0
    for i, (text, a, b, focus) in enumerate(SHOTS):
        prev_text = SHOTS[i - 1][0] if i else None
        next_text = SHOTS[i + 1][0] if i + 1 < len(SHOTS) else None
        mp3, alignment = tts(text, prev_text, next_text)
        (OUT / f"line{i}.mp3").write_bytes(mp3)
        spoken = alignment["character_end_times_seconds"][-1]
        dur = spoken + GAP
        src0, src1 = at(a), at(b)
        ratio = dur / (src1 - src0)
        if focus is None:
            # Open dialogs are centred, so frame the middle instead of cutting them in half.
            pts = [(p["t"], 960 if p.get("modal") else p["x"]) for p in timeline["pointer"] if src0 - 1 <= p["t"] <= src1] or [(src0, 960)]
        else:
            pts = [(src0, focus)]
        # Smooth the camera: ease toward each pointer target instead of jumping.
        smooth, x = [], pts[0][1]
        for ts, px in pts:
            x = x + 0.55 * (px - x)
            cx = min(max(x * SCALE - CROP_W / 2, 0), SRC_W - CROP_W)
            smooth.append((max(0.0, (ts - src0) * ratio), cx))
        segments.append(dict(i=i, src0=src0, src1=src1, dur=dur, ratio=ratio, crop=crop_expr(smooth), start=cursor))
        ws = words(alignment)
        for j, (word, w0, w1) in enumerate(ws):
            chunk0 = j - j % 3
            chunk = ws[chunk0:chunk0 + 3]
            line = " ".join((f"{{\\c{ACCENT}}}{w}{{\\c&HFFFFFF&}}" if k == j else w) for k, (w, _, _) in enumerate(chunk, chunk0))
            end = ws[j + 1][1] if j + 1 < len(ws) else spoken + GAP
            events.append((cursor + w0, cursor + end, line))
        cursor += dur
    total = cursor + 0.8  # hold the final frame under the music tail

    ass = OUT / "captions.ass"
    ass.write_text("\n".join([
        "[Script Info]", "ScriptType: v4.00+", "PlayResX: 1080", "PlayResY: 1920", "",
        "[V4+ Styles]",
        "Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding",
        "Style: Word,Segoe UI Black,86,&H00FFFFFF,&H00FFFFFF,&H00000000,&H96000000,-1,0,0,0,100,100,0,0,1,7,3,2,60,60,560,1",
        "Style: Hook,Segoe UI Black,92,&H00000000,&H00000000,&H0000D4FF,&H0000D4FF,-1,0,0,0,100,100,0,0,3,22,0,8,60,60,240,1",
        "", "[Events]", "Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text",
        f"Dialogue: 1,{ass_time(0)},{ass_time(segments[1]['start'])},Hook,,0,0,0,,{{\\fad(80,120)}}{HOOK_TEXT}",
        *[f"Dialogue: 0,{ass_time(a)},{ass_time(b)},Word,,0,0,0,,{t}" for a, b, t in events],
    ]), encoding="utf-8")

    synth_music(total, OUT / "music.wav")
    fonts = OUT / "fonts"; fonts.mkdir(exist_ok=True)
    shutil.copy("C:/Windows/Fonts/seguibl.ttf" if os.name == "nt" else "/usr/share/fonts/seguibl.ttf", fonts / "seguibl.ttf")

    parts, inputs = [], ["-i", "/w/.quality-data/readme-video/usage.webm"]
    for s in segments:
        parts.append(
            f"[0:v]trim={s['src0']:.3f}:{s['src1']:.3f},setpts=(PTS-STARTPTS)*{s['ratio']:.5f},fps=30,"
            f"crop={CROP_W}:{SRC_H}:x='{s['crop']}':y=0,scale=1080:1920:flags=lanczos,setsar=1[v{s['i']}]")
    last = segments[-1]["i"]
    parts.append("".join(f"[v{s['i']}]" for s in segments) + f"concat=n={len(segments)}:v=1:a=0[cat]")
    parts.append(f"[cat]tpad=stop_mode=clone:stop_duration=0.8,subtitles=/w/.quality-data/tiktok/captions.ass:fontsdir=/w/.quality-data/tiktok/fonts[vout]")
    for s in segments:
        inputs += ["-i", f"/w/.quality-data/tiktok/line{s['i']}.mp3"]
        parts.append(f"[{s['i'] + 1}:a]adelay={int(s['start'] * 1000)}|{int(s['start'] * 1000)},aresample=44100,aformat=channel_layouts=stereo[a{s['i']}]")
    music = len(segments) + 1
    inputs += ["-i", "/w/.quality-data/tiktok/music.wav"]
    parts.append("".join(f"[a{s['i']}]" for s in segments) + f"amix=inputs={len(segments)}:normalize=0,volume=1.6,asplit=2[voice][key]")
    parts.append(f"[{music}:a]volume=0.55[bed];[bed][key]sidechaincompress=threshold=0.03:ratio=6:attack=15:release=350[ducked]")
    parts.append("[voice][ducked]amix=inputs=2:normalize=0,alimiter=limit=0.95,loudnorm=I=-14:TP=-1.5:LRA=9[aout]")
    (OUT / "filter.txt").write_text(";\n".join(parts))
    cmd = ["docker", "run", "--rm", "-v", f"{ROOT.as_posix()}:/w", "-w", "/w", "linuxserver/ffmpeg", "-v", "error", "-y",
           *inputs, "-/filter_complex", "/w/.quality-data/tiktok/filter.txt", "-map", "[vout]", "-map", "[aout]",
           "-c:v", "libx264", "-preset", "slow", "-crf", "19", "-pix_fmt", "yuv420p", "-profile:v", "high",
           "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", "-t", f"{total:.2f}",
           "/w/.quality-data/tiktok/wiredraft-tiktok.mp4"]
    env = {**os.environ, "MSYS_NO_PATHCONV": "1"}
    subprocess.run(cmd, check=True, env=env)
    print(f"{OUT / 'wiredraft-tiktok.mp4'}  {total:.1f}s, {len(segments)} shots")


if __name__ == "__main__":
    main()
