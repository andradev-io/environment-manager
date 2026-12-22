"""Speaks one test paragraph with every Brazilian Portuguese, American English and multilingual voice into lab/demo/narrated/samples/, to pick a voice by ear."""
import asyncio

import edge_tts

from narrate import OUT, speak

PT = ("Este é o environment manager, rodando em máquinas descartáveis. No notebook, entramos com um código de uso "
      "único. O segredo fica no gopass, e o perfil guarda apenas uma referência. Então, vamos ver na prática?")
EN = ("This is environment manager, running on a few throwaway machines. On the laptop, we join with a single-use "
      "code. The secret stays in go pass, and the profile only holds a reference. So, shall we see it in action?")
async def main():
    folder = OUT / "samples"
    folder.mkdir(parents=True, exist_ok=True)
    names = sorted(v["ShortName"] for v in await edge_tts.list_voices())
    multilingual = [n for n in names if "Multilingual" in n]
    wanted = {
        "pt": (PT, [n for n in names if n.startswith("pt-BR")] + multilingual),
        "en": (EN, [n for n in names if n.startswith("en-US")]),
    }
    for lang, (text, voices) in wanted.items():
        for voice in voices:
            path = folder / f"{lang}-{voice.replace('Neural', '')}.mp3"
            try:
                await speak(text, voice, 0, path)
                print(path.name, voice)
            except Exception as error:
                print("failed", voice, type(error).__name__)


asyncio.run(main())
