"""Speaks a text in the voice of a sample, on this machine (Chatterbox Multilingual).

The sample is lab/demo/voice/reference.<ext>; without one the model's built-in voice is used, to try the setup.
    clone.py <pt|en> [text]      writes lab/demo/narrated/clone/<lang>.wav
"""
import subprocess
import sys
import time
from pathlib import Path

import imageio_ffmpeg
import torch
import torchaudio

_load = torch.load
torch.load = lambda *a, **k: _load(*a, **{"map_location": "cpu", **k})  # some weights were saved from a GPU

from chatterbox.mtl_tts import ChatterboxMultilingualTTS

ROOT = Path("/repo/lab/demo")
TEXT = {
    "pt": "Este é o environment manager. No notebook, entramos com um código de uso único. Então, vamos ver na prática?",
    "en": "This is environment manager. On the laptop, we join with a single-use code. So, shall we see it in action?",
}

lang = sys.argv[1] if len(sys.argv) > 1 else "pt"
text = sys.argv[2] if len(sys.argv) > 2 else TEXT[lang]
out = ROOT / "narrated/clone"
out.mkdir(parents=True, exist_ok=True)

reference = next((ROOT / "voice").glob("reference.*"), None)
options = {}
if reference:
    wav = "/tmp/reference.wav"
    subprocess.run([imageio_ffmpeg.get_ffmpeg_exe(), "-v", "error", "-y", "-i", str(reference), "-ac", "1",
                    "-ar", "24000", wav], check=True)
    options["audio_prompt_path"] = wav

started = time.time()
model = ChatterboxMultilingualTTS.from_pretrained(device="cpu")
loaded = time.time()
audio = model.generate(text, language_id=lang, **options)
seconds = audio.shape[-1] / model.sr
torchaudio.save(str(out / f"{lang}.wav"), audio, model.sr)
print(f"voice: {reference.name if reference else 'built-in'}; load {loaded - started:.0f}s; "
      f"{seconds:.1f}s of speech in {time.time() - loaded:.0f}s")
