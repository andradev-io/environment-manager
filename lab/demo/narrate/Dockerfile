FROM docker.io/library/python:3.13-slim
RUN pip install --no-cache-dir edge-tts==7.4.2 imageio-ffmpeg==0.8.2
ENTRYPOINT ["python", "/repo/lab/demo/narrate/narrate.py"]
