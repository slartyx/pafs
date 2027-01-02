# plain.audio.fs embedder: CLAP (laion/larger_clap_music_and_speech) on the CPU. The model is baked into the
# image, so the container needs no internet at runtime.
FROM python:3.12-slim

RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg \
 && rm -rf /var/lib/apt/lists/*

COPY requirements.txt /app/
RUN pip install --no-cache-dir --index-url https://download.pytorch.org/whl/cpu torch==2.16.0 \
 && pip install --no-cache-dir -r /app/requirements.txt

# the revision is pinned: another one could give other vectors than those already stored
ARG MODEL_ID=laion/larger_clap_music_and_speech
ARG MODEL_REVISION=195c3a3e68faebb3e2088b9a79e79b43ddbda76b
ENV MODEL_ID=$MODEL_ID MODEL_DIR=/models/clap HF_HUB_DISABLE_TELEMETRY=1
RUN MODEL_REVISION=$MODEL_REVISION python -c "import os; from transformers import ClapModel, ClapProcessor; \
d=os.environ['MODEL_DIR']; m=os.environ['MODEL_ID']; r=os.environ['MODEL_REVISION']; \
ClapProcessor.from_pretrained(m, revision=r).save_pretrained(d); ClapModel.from_pretrained(m, revision=r).save_pretrained(d)" \
 && rm -rf /root/.cache/huggingface \
 && chmod -R a+rX /models

COPY app.py /app/
RUN useradd -r -u 65532 embedder
USER 65532
# MALLOC_ARENA_MAX: glibc keeps freed memory per thread, without a limit that grows over a long analysis
ENV TORCH_THREADS=6 PORT=8000 HF_HUB_OFFLINE=1 TRANSFORMERS_OFFLINE=1 HF_HOME=/tmp/hf MALLOC_ARENA_MAX=2
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=5s --start-period=120s CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8000/health', timeout=3)"
CMD ["python", "/app/app.py"]
