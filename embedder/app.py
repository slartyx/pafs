"""plain.audio.fs embedder: turns audio excerpts and text into CLAP vectors.

Stateless HTTP service, no file access of its own: the Go server reads the audio (with its
brakes against slow shares) and posts the bytes here.

  POST /embed/audio   body = encoded audio (mp3/flac/...), returns {"embedding": [...], ...}
  POST /embed/text    {"texts": ["dark rolling techno", ...]}, returns {"embeddings": [[...], ...]}
  GET  /health        model name, vector size, threads

All vectors are L2-normalised, so cosine similarity = dot product.
"""

import ctypes
import json
import os
import subprocess
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import numpy as np
import torch
from transformers import ClapModel, ClapProcessor

MODEL_ID = os.environ.get("MODEL_ID", "laion/larger_clap_music_and_speech")
MODEL_DIR = os.environ.get("MODEL_DIR", "/models/clap")
THREADS = int(os.environ.get("TORCH_THREADS", "6"))
SR = 48000
WINDOW = 10 * SR  # CLAP looks at 10 s at a time
MAX_WINDOWS = int(os.environ.get("MAX_WINDOWS", "3"))
MAX_BODY = 32 << 20
MAX_SECONDS = 300  # decoded at most: an excerpt is ~30 s, more only comes from a file with a wrong bitrate
IDLE_TRIM = 30  # seconds without a request after which freed memory goes back to the system

torch.set_num_threads(THREADS)
processor = ClapProcessor.from_pretrained(MODEL_DIR)
model = ClapModel.from_pretrained(MODEL_DIR).eval()
# one inference at a time (torch already uses THREADS cores) and always on the same thread: each thread
# that runs the model keeps its own OpenMP workers and malloc arenas
infer_thread = ThreadPoolExecutor(1, "infer")
features_lock = threading.Lock()
last_request = time.monotonic()


def features(out):
    # transformers returns a tensor (older versions) or an output object (newer ones)
    if isinstance(out, torch.Tensor):
        return out
    for name in ("audio_embeds", "text_embeds", "pooler_output"):
        v = getattr(out, name, None)
        if v is not None:
            return v
    return out[0]


def normalise(v: np.ndarray) -> np.ndarray:
    n = np.linalg.norm(v, axis=-1, keepdims=True)
    return v / np.maximum(n, 1e-12)


def decode(data: bytes) -> np.ndarray:
    """Any format ffmpeg knows -> mono float32 at 48 kHz. Excerpts cut out of the middle of a
    file decode fine: the decoders resync on the next frame."""
    p = subprocess.run(
        ["ffmpeg", "-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-t", str(MAX_SECONDS), "-f", "f32le", "-ac", "1", "-ar", str(SR), "pipe:1"],
        input=data, capture_output=True, timeout=60,
    )
    pcm = np.frombuffer(p.stdout, dtype=np.float32)
    if pcm.size < SR:  # less than a second: nothing usable
        raise ValueError("could not decode audio: " + p.stderr.decode(errors="replace").strip()[-300:])
    # a damaged frame can decode to NaN, inf or absurd levels: one such sample turns the whole
    # vector into NaN, so those become silence (real audio stays around -1..1)
    if -100 < pcm.min() and pcm.max() < 100:  # the usual case, without copies; false with a NaN
        return pcm
    ok = np.abs(pcm) < 100
    if ok.mean() < 0.5:
        raise ValueError("audio is damaged")
    return np.where(ok, pcm, np.float32(0))


def windows(pcm: np.ndarray) -> list[np.ndarray]:
    """Up to MAX_WINDOWS non-overlapping 10 s windows, spread over the excerpt."""
    if pcm.size <= WINDOW:
        return [pcm]
    n = min(MAX_WINDOWS, pcm.size // WINDOW)
    step = (pcm.size - WINDOW) // max(n - 1, 1)
    return [pcm[i * step : i * step + WINDOW] for i in range(n)]


def infer_audio(mels: torch.Tensor) -> tuple[np.ndarray, float]:
    t = time.perf_counter()  # model time only, not the wait for the thread
    with torch.inference_mode():
        emb = features(model.get_audio_features(input_features=mels)).numpy()
    return emb, (time.perf_counter() - t) * 1000


def infer_text(inputs) -> np.ndarray:
    with torch.inference_mode():
        return features(model.get_text_features(**inputs)).numpy()


def trim_when_idle() -> None:
    """glibc keeps freed memory; give it back once the analysis is over."""
    libc = ctypes.CDLL(None)
    trimmed = 0.0
    while True:
        time.sleep(5)
        seen = last_request
        if seen != trimmed and time.monotonic() - seen > IDLE_TRIM:
            libc.malloc_trim(0)
            trimmed = seen


def embed_audio(data: bytes) -> dict:
    t0 = time.perf_counter()
    pcm = decode(data)
    decode_ms = (time.perf_counter() - t0) * 1000
    wins = windows(pcm)
    seconds, count = pcm.size / SR, len(wins)
    with features_lock:  # window by window: the extractor works on float64 copies
        mels = [
            processor.feature_extractor([w], sampling_rate=SR, return_tensors="pt", padding="repeatpad", truncation="rand_trunc")["input_features"]
            for w in wins
        ]
    del pcm, wins  # not needed while waiting for the model
    emb, infer_ms = infer_thread.submit(infer_audio, torch.cat(mels)).result()
    v = normalise(normalise(emb).mean(axis=0))
    if not np.isfinite(v).all():  # NaN is no JSON either; 400: this track is skipped, not tried again
        raise ValueError("no usable vector for this audio")
    return {
        "embedding": v.round(6).tolist(),
        "windows": count,
        "seconds": round(seconds, 1),
        "decodeMs": round(decode_ms),
        "inferMs": round(infer_ms),
    }


def embed_text(texts: list[str]) -> list[list[float]]:
    inputs = processor.tokenizer(texts, padding=True, truncation=True, return_tensors="pt")
    emb = infer_thread.submit(infer_text, inputs).result()
    return normalise(emb).round(6).tolist()


class Handler(BaseHTTPRequestHandler):
    def send(self, status: int, obj) -> None:
        body = json.dumps(obj).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def read_body(self) -> bytes:
        n = int(self.headers.get("Content-Length") or 0)
        if n <= 0 or n > MAX_BODY:
            raise ValueError("body missing or too large")
        return self.rfile.read(n)

    def do_GET(self):
        if self.path == "/health":
            self.send(200, {"model": MODEL_ID, "dim": model.config.projection_dim, "threads": THREADS})
        else:
            self.send(404, {"error": "not found"})

    def do_POST(self):
        global last_request
        last_request = time.monotonic()
        try:
            if self.path == "/embed/audio":
                self.send(200, embed_audio(self.read_body()))
            elif self.path == "/embed/text":
                texts = json.loads(self.read_body()).get("texts") or []
                if not texts or len(texts) > 32 or not all(isinstance(t, str) and 0 < len(t) <= 500 for t in texts):
                    raise ValueError("expected {texts: [1-32 strings of 1-500 chars]}")
                self.send(200, {"embeddings": embed_text(texts)})
            else:
                self.send(404, {"error": "not found"})
        except (ValueError, json.JSONDecodeError, subprocess.TimeoutExpired) as e:
            self.send(400, {"error": str(e)})
        except Exception as e:  # noqa: BLE001 - report, keep serving
            self.send(500, {"error": f"{type(e).__name__}: {e}"})

    def log_message(self, fmt, *args):  # quiet: the Go side logs
        pass


def self_check() -> None:
    """A checkpoint with untrained projection layers (laion/larger_clap_music on the hub) gives
    every text the same vector. Refuse to start rather than fill the index with noise."""
    a, b = embed_text(["a dog barking", "dark hypnotic techno"])
    cos = float(np.dot(a, b))
    if cos > 0.95:
        raise SystemExit(f"model self-check failed: unrelated texts are {cos:.3f} similar (broken checkpoint?)")
    print(f"self-check ok (dog~techno {cos:.2f})", flush=True)


if __name__ == "__main__":
    self_check()
    port = int(os.environ.get("PORT", "8000"))
    print(f"embedder: {MODEL_ID}, dim {model.config.projection_dim}, {THREADS} threads, port {port}", flush=True)
    threading.Thread(target=trim_when_idle, daemon=True).start()
    ThreadingHTTPServer(("0.0.0.0", port), Handler).serve_forever()
