import { useMemo } from "react";
import qrcode from "qrcode-generator";

// Qr draws text as a QR code. It is black on white, with a quiet zone, in
// light and dark mode, since a phone camera needs the contrast.
export function Qr({ text, label, big }: { text: string; label: string; big?: boolean }) {
  const made = useMemo(() => {
    const qr = qrcode(0, "L");
    try {
      qr.addData(text);
      qr.make();
    } catch {
      return null;
    }
    const n = qr.getModuleCount();
    const quiet = 4;
    let d = "";
    for (let r = 0; r < n; r++) {
      for (let c = 0; c < n; c++) {
        if (qr.isDark(r, c)) d += `M${c + quiet} ${r + quiet}h1v1h-1z`;
      }
    }
    return { d, size: n + 2 * quiet };
  }, [text]);
  if (!made) return <p className="bad">This text is too big for a QR code. Copy the code below instead.</p>;
  const { d, size } = made;
  return (
    <svg className={big ? "qr big" : "qr"} viewBox={`0 0 ${size} ${size}`} role="img" aria-label={label} shapeRendering="crispEdges">
      <rect width={size} height={size} fill="#fff" />
      <path d={d} fill="#000" />
    </svg>
  );
}
