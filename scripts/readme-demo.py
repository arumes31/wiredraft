"""Cut the README hero loop from the walkthrough GIF and the trace screenshot.

Run from the repository root after scripts/readme-media.mjs (needs Pillow):
    python scripts/readme-demo.py
A new recording needs new frame numbers in SHOTS.
"""

from pathlib import Path

from PIL import Image

GIF = "assets/readme/usage.gif"
TRACE = "assets/readme/screenshots/trace.png"
OUTPUT = Path(".github/assets/demo.webp")
SIZE = (960, 480)
# First frame, last frame, and 2:1 crop in the 1920x1080 recording.
SHOTS = [
    (363, 389, (270, 370, 950, 710)),  # cable the firewalls and switches
    (411, 430, (860, 370, 1600, 740)),  # cable the servers to the patch panel
    (460, 465, (510, 300, 1410, 750)),  # open the trace dialog
]
TRACE_CROP = (264, 350, 1584, 1010)


def crop(image, box):
    return image.convert("RGB").crop(box).resize(SIZE, Image.Resampling.LANCZOS)


frames, durations = [], []
with Image.open(GIF) as recording:
    for first, last, box in SHOTS:
        for index in range(first, last + 1):
            recording.seek(index)
            frame = crop(recording, box)
            if index == first and frames:  # blend each cut so it does not flash
                frames.append(Image.blend(frames[-1], frame, 0.5))
                durations.append(90)
            frames.append(frame)
            durations.append(recording.info["duration"])
with Image.open(TRACE) as screenshot:
    result = crop(screenshot, TRACE_CROP)
for alpha in (0.35, 0.7):
    frames.append(Image.blend(frames[-1], result, alpha))
    durations.append(90)
frames.append(result)
durations.append(4000)

frames[0].save(OUTPUT, save_all=True, append_images=frames[1:], duration=durations, loop=0, quality=62, method=4)
size = OUTPUT.stat().st_size
print(f"{OUTPUT}: {size} bytes, {sum(durations) / 1000:.1f} s")
assert size < 1_000_000 and sum(durations) <= 12_000, "the README loop must stay under 1 MB and 12 s"
