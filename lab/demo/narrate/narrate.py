#!/usr/bin/env python3
"""Voices docs/showcase/demo-narration.md onto the demo videos.

Each "## ... (`name.mp4`, m:ss)" section is one video; each "[m:ss]" line starts a paragraph that is spoken from that
time. A paragraph longer than its slot is spoken again slightly faster.

Your own voice: "--page" writes lab/demo/voice/record.html, which records one take per paragraph. A video with takes in
lab/demo/voice/ (<video>-NN.webm, .wav, .m4a or .mp3) uses them and needs all of its paragraphs. Otherwise the text is
sent to Microsoft's online speech service by edge-tts. Run it through narrate.sh.
"""
import asyncio
import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

import edge_tts
import imageio_ffmpeg

ROOT = Path("/repo")
SCRIPT = ROOT / "docs/showcase/demo-narration.md"
MEDIA = ROOT / "docs/showcase/media"
OUT = ROOT / "lab/demo/narrated"
TAKES = ROOT / "lab/demo/voice"
FFMPEG = imageio_ffmpeg.get_ffmpeg_exe()
VOICE = os.environ.get("VOICE", "")
MAX_RATE = 15  # percent; faster than this sounds rushed, so it is reported instead


def seconds(stamp):
    minutes, secs = stamp.split(":")
    return int(minutes) * 60 + float(secs)


def parse(text):
    """Returns {video file name: [(start, paragraph)]}."""
    videos, name, start, lines = {}, None, None, []

    def flush():
        nonlocal start, lines
        if name and start is not None:
            videos[name].append((start, " ".join(lines)))
        start, lines = None, []

    for line in text.splitlines():
        heading = re.match(r"## .*\(`([\w.-]+\.mp4)`", line)
        stamp = re.match(r"\[(\d+:\d\d(?:\.\d+)?)\]\s*$", line)
        if line.startswith("#"):
            flush()
            if heading:
                name = heading.group(1)
                videos[name] = []
            elif line.startswith("## "):
                name = None
        elif stamp:
            flush()
            start = seconds(stamp.group(1))
        elif start is not None:
            if line.strip():
                lines.append(line.strip())
            else:
                flush()
    flush()
    return videos


def take(name, number):
    found = [TAKES / f"{name[:-4]}-{number:02d}.{ext}" for ext in ("webm", "wav", "m4a", "mp3")]
    return next((path for path in found if path.exists()), None)


def clean(source, path, speed=1.0):
    """Trims the silence around a recorded take and evens its loudness."""
    trim = "silenceremove=start_periods=1:start_threshold=-45dB:start_silence=0.1,areverse"
    graph = f"highpass=f=80,{trim},{trim},atempo={speed:.3f},loudnorm=I=-20:TP=-2:LRA=11"
    subprocess.run([FFMPEG, "-v", "error", "-y", "-i", str(source), "-af", graph, "-ar", "48000", "-ac", "1",
                    str(path)], check=True)


def duration(path):
    info = subprocess.run([FFMPEG, "-i", str(path)], capture_output=True, text=True).stderr
    h, m, s = re.search(r"Duration: (\d+):(\d+):([\d.]+)", info).groups()
    return int(h) * 3600 + int(m) * 60 + float(s)


async def speak(text, voice, rate, path):
    for attempt in range(5):  # the service now and then closes a connection without audio
        try:
            return await edge_tts.Communicate(text, voice, rate=f"+{rate}%").save(str(path))
        except edge_tts.exceptions.NoAudioReceived as error:
            last = error
        except Exception as error:  # ConnectionClosedBeforeAudio and network errors
            last = error
        await asyncio.sleep(3 * (attempt + 1))
    raise last


async def narrate(name, paragraphs, work):
    video = MEDIA / name
    total = duration(video)
    takes = [take(name, i + 1) for i in range(len(paragraphs))]
    own = any(takes)
    if own and not all(takes):
        missing = ", ".join(str(i + 1) for i, path in enumerate(takes) if not path)
        print(f"{name}: skipped, no recording for paragraph {missing}")
        return
    voice = VOICE or ("en-AU-WilliamMultilingualNeural" if ".pt." in name else "en-US-BrianMultilingualNeural")
    print(f"{name}: voice {'your recordings' if own else voice}")
    clips, previous_end = [], 0.0
    for i, (start, text) in enumerate(paragraphs):
        slot = (paragraphs[i + 1][0] if i + 1 < len(paragraphs) else total) - start - 0.3
        path = work / f"{name}-{i}.{'wav' if own else 'mp3'}"
        rate = 0
        if own:
            clean(takes[i], path)
        else:
            await speak(text, voice, rate, path)
        length = duration(path)
        if length > slot:
            rate = min(MAX_RATE, int((length / slot - 1) * 100) + 2)
            if own:
                clean(takes[i], path, 1 + rate / 100)
            else:
                await speak(text, voice, rate, path)
            length = duration(path)
        # a clip still too long pushes the next one back instead of talking over it
        at = max(start, previous_end + 0.2 if i else start)
        previous_end = at + length
        note = " OVERRUN" if length > slot else ""
        print(f"  {start:6.1f}  slot {slot:5.1f}s  spoken {length:5.1f}s  rate +{rate}%  pause {slot + 0.3 - length:4.1f}s{note}")
        clips.append((at, path))

    args = [FFMPEG, "-v", "error", "-y", "-i", str(video)]
    for _, path in clips:
        args += ["-i", str(path)]
    graph = ";".join(f"[{i}:a]adelay={int(at * 1000)}:all=1[a{i}]" for i, (at, _) in enumerate(clips, 1))
    graph += ";" + "".join(f"[a{i}]" for i in range(1, len(clips) + 1))
    graph += f"amix=inputs={len(clips)}:normalize=0,apad[out]"
    args += ["-filter_complex", graph, "-map", "0:v", "-map", "[out]", "-c:v", "copy", "-c:a", "aac", "-b:a", "96k",
             "-t", f"{total:.2f}", "-movflags", "+faststart", str(OUT / name)]
    subprocess.run(args, check=True)


def write_page(videos):
    data = {}
    for name, paragraphs in videos.items():
        total = duration(MEDIA / name)
        ends = [start for start, _ in paragraphs[1:]] + [total]
        data[name] = [{"start": start, "slot": round(end - start - 0.3, 1), "text": text}
                      for (start, text), end in zip(paragraphs, ends)]
    TAKES.mkdir(parents=True, exist_ok=True)
    page = (Path(__file__).parent / "record.html").read_text(encoding="utf-8")
    page = page.replace("__DATA__", json.dumps(data, ensure_ascii=False))
    (TAKES / "record.html").write_text(page, encoding="utf-8")
    print("wrote lab/demo/voice/record.html")


async def main():
    videos = parse(SCRIPT.read_text(encoding="utf-8"))
    if sys.argv[1:] == ["--page"]:
        return write_page(videos)
    wanted = sys.argv[1:] or list(videos)
    OUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as tmp:
        for name in wanted:
            await narrate(name, videos[name], Path(tmp))


if __name__ == "__main__":
    asyncio.run(main())
