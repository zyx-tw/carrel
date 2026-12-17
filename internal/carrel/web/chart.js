// The charts of a machine's last hour (#1754): one measure each, all with the
// same time axis. Pointing at one, or the arrow keys on it, shows that moment
// in every chart's heading, so there is no floating box to read around.

const { t } = await import(`/web/i18n.js${new URL(import.meta.url).search}`);

const svg = (tag, props) => {
  const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [k, v] of Object.entries(props)) el.setAttribute(k, v);
  return el;
};
const clock = (t) => new Date(t * 1000).toLocaleTimeString(document.documentElement.lang, { hour: "2-digit", minute: "2-digit" });

// nice is the next round number at or above n: 1, 2 or 5 times a power.
function nice(n) {
  if (!(n > 0)) return 1;
  const power = 10 ** Math.floor(Math.log10(n));
  return [1, 2, 5, 10].map((x) => x * power).find((x) => x >= n * 0.999);
}

// scaled picks the unit a chart's numbers are in, from its highest.
const units = ["B", "KB", "MB", "GB"];
function rate(top) {
  const i = Math.min(units.length - 1, Math.max(0, Math.floor(Math.log(Math.max(top, 1)) / Math.log(1000))));
  return { by: 1000 ** i, unit: ` ${units[i]}/s` };
}
const short = (n) => (n >= 100 ? n.toFixed(0) : n >= 10 ? n.toFixed(1) : n.toFixed(2)).replace(/\.0+$/, "");

// measures are what the hour shows, from machine_metrics_get's samples.
function measures(all) {
  const last = [...all].reverse().find((s) => s.maxmem) || {};
  const top = (...keys) => Math.max(0, ...all.flatMap((s) => keys.map((k) => s[k] || 0)));
  const flow = (title, a, b, names) => {
    const { by, unit } = rate(nice(top(a, b)));
    return { title, unit, max: nice(top(a, b) / by), series: [a, b].map((k, i) => ({ name: names[i], of: (s) => (s[k] === undefined ? null : s[k] / by) })) };
  };
  const gib = 2 ** 30;
  return [
    { title: "CPU", unit: "%", max: 100, series: [{ name: "CPU", of: (s) => (s.cpu === undefined ? null : s.cpu * 100) }] },
    { title: "Memory", unit: " GiB", max: (last.maxmem || gib) / gib, series: [{ name: "Memory", of: (s) => (s.mem === undefined ? null : s.mem / gib) }] },
    flow("Network", "netin", "netout", ["In", "Out"]),
    flow("Disk", "diskread", "diskwrite", ["Read", "Write"]),
  ];
}

// charts draws every measure of the samples and returns the elements.
export function charts(h, all) {
  const from = all[0].time, span = all.at(-1).time - from || 1;
  const x = (s) => ((s.time - from) / span) * 100;
  const drawn = [];
  const show = (i) => drawn.forEach((d) => d.at(i));
  for (const m of measures(all)) {
    const points = m.series.map((one) => all.map(one.of));
    const known = points[0].findLastIndex((v) => v !== null);
    const value = m.series.map(() => h("b.num"));
    const at = h("span.sub.num");
    const plot = svg("svg", { viewBox: "0 0 100 100", preserveAspectRatio: "none", "aria-hidden": "true" });
    plot.append(svg("path", { d: "M0 0H100M0 50H100M0 100H100", class: "grid-line" }));
    points.forEach((values, n) => {
      let line = "", area = "", start = null;
      values.forEach((v, i) => {
        if (v === null) return;
        const p = `${x(all[i]).toFixed(2)} ${(100 - Math.min(100, (v / m.max) * 100)).toFixed(2)}`;
        if (start === null || values[i - 1] === null) { start = x(all[i]); line += `M${p}`; area += `M${start.toFixed(2)} 100L${p}`; } else { line += `L${p}`; area += `L${p}`; }
        if (values[i + 1] === null || i === values.length - 1) area += `L${x(all[i]).toFixed(2)} 100Z`;
      });
      if (points.length === 1) plot.append(svg("path", { d: area, class: "area" }));
      plot.append(svg("path", { d: line, class: `line s${n + 1}` }));
    });
    const cross = h("i.cross", { hidden: true });
    const say = (i) => m.series.map((one, n) => `${m.series.length > 1 ? `${t(one.name)} ` : ""}${points[n][i] === null ? t("none") : short(points[n][i]) + m.unit}`).join(", ");
    const highest = Math.max(...points.flat().filter((v) => v !== null), 0);
    const box = h("div.plot", { tabindex: "0", role: "img", "aria-label": t("{title}, the last hour. Now {now}. Highest {highest}", { title: t(m.title), now: known < 0 ? t("none") : say(known), highest: `${short(highest)}${m.unit}` }) }, plot, cross);
    const put = (i) => {
      const j = i === null ? known : i;
      m.series.forEach((_, n) => { value[n].textContent = j < 0 || points[n][j] === null ? t("none") : short(points[n][j]) + m.unit; });
      at.textContent = i === null ? "" : clock(all[i].time);
      cross.hidden = i === null;
      if (i !== null) cross.style.left = `${x(all[i])}%`;
    };
    let here = all.length - 1;
    box.addEventListener("pointermove", (e) => { const r = box.getBoundingClientRect(); here = Math.round(Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)) * (all.length - 1)); show(here); });
    box.addEventListener("pointerleave", () => show(null));
    box.addEventListener("blur", () => show(null));
    box.addEventListener("keydown", (e) => {
      const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
      if (!step) return;
      e.preventDefault();
      here = Math.min(all.length - 1, Math.max(0, here + step));
      show(here);
    });
    put(null);
    drawn.push({ at: put, el: h("div.chart",
      h("div.line", h("span.name", m.title), at, h("span.values", m.series.map((one, n) => h("span", m.series.length > 1 && h(`i.key.s${n + 1}`), m.series.length > 1 && h("span.sub", one.name), value[n])))),
      h("div.frame", h("div.sub.num.scale", short(m.max) + m.unit), box),
      h("div.sub.num.times", h("span", clock(from)), h("span", clock(all.at(-1).time)))) });
  }
  return drawn.map((d) => d.el);
}
