FROM docker.io/library/python:3.11-slim
# setuptools: the watermarker chatterbox uses still imports pkg_resources
RUN pip install --no-cache-dir chatterbox-tts "setuptools<81" imageio-ffmpeg==0.6.0
ENV HF_HOME=/models
ENTRYPOINT ["python", "/repo/lab/demo/voiceclone/clone.py"]
