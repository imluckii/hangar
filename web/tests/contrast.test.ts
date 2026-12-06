import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { PROVIDERS, providerColor } from "../src/lib/palette.ts";

/*
 * The owner's floor, computed from the tokens themselves rather than read
 * off a screenshot: every text token clears 4.5:1 on every surface a panel
 * page, a hovered row or a menu can put under it, and every color that
 * carries data by itself (the accent, the statuses, each provider's series)
 * clears 3:1.
 */

/** The tokens exactly as `@theme` declares them. */
const css = readFileSync(new URL("../src/index.css", import.meta.url), "utf8");

function token(name: string): string {
  const m = css.match(new RegExp(`--${name}:\\s*([^;]+);`));
  assert.ok(m, `--${name} is declared in @theme`);
  return m[1].trim();
}

/** "#rrggbb" or "rgb(r g b / a)" as red, green, blue and alpha. */
function rgba(c: string): [number, number, number, number] {
  const hex = /^#([0-9a-f]{6})$/i.exec(c);
  if (hex) {
    const n = parseInt(hex[1], 16);
    return [(n >> 16) & 255, (n >> 8) & 255, n & 255, 1];
  }
  const m = /[\d.]+/g.exec(c)?.map(Number) ?? [];
  assert.equal(m.length, 3, `${c} is an opaque rgb() color`);
  return [m[0], m[1], m[2], 1];
}

/** WCAG relative luminance. */
function luminance(c: string): number {
  const [r, g, b] = rgba(c);
  const f = (v: number) => {
    v /= 255;
    return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
}

/** WCAG contrast ratio, to two decimals (what an auditor reads off). */
function ratio(a: string, b: string): number {
  const [x, y] = [luminance(a), luminance(b)];
  return Math.round(((Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)) * 100) / 100;
}

/** Every opaque surface the panel sets text on. */
const surfaces = ["color-page", "color-card", "color-raised", "color-float"];

test("every text token clears 4.5:1 on the page, a card, a raised row and a float", () => {
  for (const ink of ["color-ink", "color-ink-2", "color-ink-3", "color-accent-ink", "color-ok", "color-warn", "color-bad-ink"]) {
    for (const surface of surfaces) {
      const r = ratio(token(ink), token(surface));
      assert.ok(r >= 4.5, `${ink} on ${surface} is ${r}:1`);
    }
  }
});

test("the accent, the statuses and the near-black text on them clear their floors", () => {
  // text on the accent: the primary button, a calendar's selected day
  assert.ok(ratio(token("color-on-accent"), token("color-accent")) >= 4.5);
  // text on red: the one filled destructive button, inside a confirm
  assert.ok(ratio(token("color-on-accent"), token("color-bad")) >= 4.5);
  // the fills themselves, as graphics on the card and on a raised row
  for (const fill of ["color-accent", "color-ok", "color-warn", "color-bad"]) {
    for (const surface of ["color-card", "color-raised"]) {
      const r = ratio(token(fill), token(surface));
      assert.ok(r >= 3, `${fill} on ${surface} is ${r}:1`);
    }
  }
});

test("the ramp steps up: page, card, float, raised", () => {
  const l = (name: string) => luminance(token(name));
  assert.ok(l("color-page") < l("color-card"));
  assert.ok(l("color-card") < l("color-float"));
  assert.ok(l("color-float") < l("color-raised"));
});

test("every provider's series color clears 3:1 on a card and on a hovered row", () => {
  // one table: each known id, its fallback name, its hue. Custom providers
  // and unknown ids take the neutral slate, never a hue that means another one
  assert.deepEqual(
    PROVIDERS.map((p) => `${p.id} ${p.label} ${p.color}`),
    [
      "codex Codex #4d8df5",
      "claude Claude #7d94a6",
      "grok Grok #e8619f",
      "opencode-go OpenCode Go #f2c14e",
      "zai Z.ai #8f6fe8",
      "tinygrad Tinygrad #3fbfb2",
      "cursor Cursor #7d94a6",
      "other Unknown provider #7d94a6",
    ],
  );
  for (const p of PROVIDERS) {
    for (const surface of ["color-card", "color-raised"]) {
      const r = ratio(p.color, token(surface));
      assert.ok(r >= 3, `${p.id} on ${surface} is ${r}:1`);
    }
  }
  // an unknown provider is the slate, never a color that means another one
  assert.equal(providerColor("nope"), providerColor("other"));
  assert.equal(providerColor(undefined), providerColor("other"));
  assert.equal(providerColor("some-custom-gateway"), providerColor("other"));
});
