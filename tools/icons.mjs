// Run node tools/icons.mjs after editing the artwork. Only regeneration
// requires rsvg-convert (brew install librsvg). Commit the rendered PNGs.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";

mkdirSync("icons", { recursive: true });
const svg = content => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">${content}</svg>`;
function png(name, source, size = 32) {
  execFileSync("rsvg-convert", ["-w", String(size), "-o", "icons/" + name + ".png"], { input: source });
}

// Share the exact mobile artwork across the app bundle and desktop web views.
const tile = readFileSync("web/mobile-public/favicon.svg", "utf8");
writeFileSync("web/src/honk.svg", tile);
png("app", tile, 1024);
png("color", tile, 64);

// The menu bar shows the goose as a plain silhouette, like the system icons.
// macOS tints it as a template.
const head = "M21 19C25 9 42 1 53 8C61 13 62 24 60 32C58 42 62 52 59 62H37C42 54 59 42 54 34Q50 28 43 33Q36 38 25 39Z";
const beak = "M21 19 3.5 22Q-1 24 3 26.5L20 30 8 43Q6 47 10.5 46L25.5 39 29 29Z";
const goose = `<path d="${head}" fill="white"/>
  <path d="${beak}" fill="white" stroke="black" stroke-width="3" stroke-linejoin="round"/>
  <path d="${beak}" fill="white"/>
  <circle cx="34" cy="17" r="4.2" fill="black"/>`;
const arrow = "M0 6V-6M-5 -1L0 -6L5 -1";
const warning = "M0 -6V0 M0 5v.1";
const mark = path => `<path d="${path}" stroke="black" stroke-width="4" stroke-linecap="round" stroke-linejoin="round" fill="none"/>`;
function template(name, path, item = false) {
  const center = item ? "32 32" : "49 49";
  const scale = item ? 2 : 1;
  const badge = content => `<g transform="translate(${center}) scale(${scale})">${content}</g>`;
  png(name, svg(`
    <mask id="cut">
      <rect width="64" height="64" fill="black"/>
      ${item ? "" : goose}
      ${path ? badge('<circle r="17" fill="black"/><circle r="14" fill="white"/>' + mark(path)) : ""}
    </mask>
    <g mask="url(#cut)">
      ${item ? "" : `<rect width="64" height="64"/>`}
      ${path ? badge('<circle r="14"/>') : ""}
    </g>`));
}
template("tray");
template("warning", warning);
template("update", arrow);
template("update-item", arrow, true);
