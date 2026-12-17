import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";

const honk = process.env.HONK_URL ?? "http://127.0.0.1:4665";

// For `npm run dev`, click Open UI in honk's menu. Set HONK_URL only when honk could not take port 4665.
// honk refuses a write whose Origin is not its own address. changeOrigin sets only
// the Host header, so the proxy also sets Origin to honk's address. It does this
// only for a page of this dev server on localhost or 127.0.0.1, so a page on
// another site still fails.
export default defineConfig(({ mode }) => ({
  plugins: mode === "mobile" ? [react(), mobileIndex()] : [react()],
  ...(mode === "mobile" ? mobile : desktop),
  server: {
    proxy: {
      "/api": {
        target: honk,
        changeOrigin: true,
        configure: (proxy) => {
          proxy.on("proxyReq", (proxyReq, req) => {
            // The port comes from the socket, not from a header that the client sets.
            const port = req.socket.localPort;
            const ours = [`http://localhost:${port}`, `http://127.0.0.1:${port}`];
            if (ours.includes(req.headers.origin ?? "")) {
              proxyReq.setHeader("origin", new URL(honk).origin);
            }
          });
        },
      },
    },
  },
}));

const desktop = {
  build: {
    // ELK alone is about 1.5 MB.
    chunkSizeWarningLimit: 2000,
    rolldownOptions: {
      input: { index: "index.html", graph: "graph.html", pair: "pair.html", nats: "nats.html", settings: "settings.html" },
    },
  },
};

// `vite build --mode mobile` builds the phone PWA for GitHub Pages. It writes to
// dist-mobile, not dist, so the honk binary does not embed the PWA.
const mobile = {
  base: "/",
  publicDir: "mobile-public",
  build: {
    outDir: "dist-mobile",
    rolldownOptions: {
      input: { mobile: "mobile.html" },
    },
  },
};

// GitHub Pages serves index.html at /, so the mobile page takes that name.
function mobileIndex(): Plugin {
  return {
    name: "honk-mobile-index",
    enforce: "post",
    generateBundle(_, bundle) {
      const page = bundle["mobile.html"];
      if (page) page.fileName = "index.html";
    },
  };
}
