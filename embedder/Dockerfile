# plain.audio.fs embedder: CLAP (laion/larger_clap_music_and_speech) on the CPU. The model is baked into the
# image, so the container needs no internet at runtime.
FROM python:3.12-slim

RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg \
 && rm -rf /var/lib/apt/lists/*

COPY requirements.txt /app/
RUN pip install --no-cache-dir --index-url https://download.pytorch.org/whl/cpu torch==2.5.1 \
 && pip install --no-cache-dir -r /app/requirements.txt

ARG MODEL_ID=laion/larger_clap_music_and_speech
ENV MODEL_ID=$MODEL_ID MODEL_DIR=/models/clap HF_HUB_DISABLE_TELEMETRY=1
RUN python -c "import os; from transformers import ClapModel, ClapProcessor; \
d=os.environ['MODEL_DIR']; m=os.environ['MODEL_ID']; \
ClapProcessor.from_pretrained(m).save_pretrained(d); ClapModel.from_pretrained(m).save_pretrained(d)" \
 && rm -rf /root/.cache/huggingface \
 && chmod -R a+rX /models

COPY app.py /app/
RUN useradd -r -u 65532 embedder
USER 65532
ENV TORCH_THREADS=6 PORT=8000 HF_HUB_OFFLINE=1 TRANSFORMERS_OFFLINE=1 HF_HOME=/tmp/hf
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=5s --start-period=120s CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8000/health', timeout=3)"
CMD ["python", "/app/app.py"]
