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

// Reverse the mobile profile out of a rounded tile for macOS template tinting.
const portrait = tile.slice(tile.indexOf("<clipPath"), tile.indexOf("</svg>"))
  .replace("#446ac4", "white").replace("#fff9ef", "black")
  .replace("#ff721f", "black").replace("#171415", "white")
  .replace('r="3.6"', 'r="4.5"');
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
      ${item ? "" : portrait + '<rect x="2" y="2" width="60" height="60" rx="10" fill="none" stroke="white" stroke-width="4"/>'}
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
