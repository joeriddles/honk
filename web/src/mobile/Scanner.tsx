import { useEffect, useRef } from "react";
import jsQR from "jsqr";

const maxWidth = 640;
const scanEveryMs = 125; // about 8 scans a second

// Scanner opens the rear camera. It calls onCode for each QR code it reads.
// onCode returns true to accept the code: the scanner then stops the camera.
// It returns false for a bad code, and the scanner keeps scanning.
export function Scanner({
  onCode,
  onError,
}: {
  onCode: (text: string) => boolean;
  onError: (msg: string) => void;
}) {
  const video = useRef<HTMLVideoElement>(null);
  const handlers = useRef({ onCode, onError });
  handlers.current = { onCode, onError };

  useEffect(() => {
    let stop = false;
    let stream: MediaStream | undefined;
    const canvas = document.createElement("canvas");
    const ctx = canvas.getContext("2d", { willReadFrequently: true });
    const release = () => {
      stop = true;
      stream?.getTracks().forEach((t) => t.stop());
      if (video.current) video.current.srcObject = null;
    };

    let last = 0;
    const tick = (v: HTMLVideoElement, now: number) => {
      if (stop) return;
      if (ctx && now - last >= scanEveryMs && v.readyState === v.HAVE_ENOUGH_DATA && v.videoWidth > 0) {
        last = now;
        const scale = Math.min(1, maxWidth / v.videoWidth);
        canvas.width = Math.round(v.videoWidth * scale);
        canvas.height = Math.round(v.videoHeight * scale);
        ctx.drawImage(v, 0, 0, canvas.width, canvas.height);
        const img = ctx.getImageData(0, 0, canvas.width, canvas.height);
        const hit = jsQR(img.data, img.width, img.height, { inversionAttempts: "dontInvert" });
        if (hit?.data && handlers.current.onCode(hit.data)) {
          release();
          return;
        }
      }
      requestAnimationFrame((t) => tick(v, t));
    };

    navigator.mediaDevices
      .getUserMedia({ video: { facingMode: "environment" }, audio: false })
      .then((s) => {
        stream = s;
        const v = video.current;
        if (stop || !v) return release();
        v.srcObject = s;
        return v.play().then(() => tick(v, performance.now()));
      })
      .catch(() => {
        release();
        handlers.current.onError("The camera is not available. Allow it, or paste the code.");
      });

    return release;
  }, []);

  return <video ref={video} muted playsInline style={{ width: "100%", borderRadius: 12, background: "#000" }} />;
}
