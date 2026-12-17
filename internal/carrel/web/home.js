// The home page's Install menu: copy a prompt, close on Escape or a click
// outside. The links in the menu work without this script.

const { t } = await import(`/web/i18n.js${new URL(import.meta.url).search}`);

for (const button of document.querySelectorAll("[data-copy]")) {
  button.addEventListener("click", async () => {
    const hint = button.querySelector(".hint");
    try {
      await navigator.clipboard.writeText(button.dataset.copy);
      hint.textContent = t("Copied");
    } catch {
      hint.textContent = t("Copy failed");
    }
    setTimeout(() => (hint.textContent = ""), 2000);
  });
}

const menus = () => document.querySelectorAll("details.menu[open]");
document.addEventListener("click", (e) => {
  for (const d of menus()) if (!d.contains(e.target)) d.open = false;
});
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  for (const d of menus()) {
    d.open = false;
    d.querySelector("summary").focus();
  }
});

// How it works plays its session turn by turn (ui.zyx.tw agent-session):
// the prompt is typed into the input line, the agent thinks, calls a tool
// and answers, and the log scrolls up. It plays while on screen and starts
// over after the last turn. Under reduced motion the whole session stays.
const session = document.querySelector("[data-session]");
if (session && !matchMedia("(prefers-reduced-motion: reduce)").matches) {
  const TYPE = 40, THINK = 900, RUN = 1100, REST = 1800, HOLD = 6000;
  const turns = [...session.querySelectorAll(".turn")];
  const typed = session.querySelector(".typed");
  const steps = turns.flatMap((t, turn) => [
    { turn, beat: "typing", ms: t.dataset.prompt.length * TYPE + 400 },
    { turn, beat: "thinking", ms: THINK },
    { turn, beat: "tool", ms: RUN },
    { turn, beat: "reply", ms: turn === turns.length - 1 ? HOLD : REST },
  ]);
  const order = ["typing", "thinking", "tool", "reply"];
  const show = (el, on) => (el.hidden = !on);
  const draw = (step, ms) => {
    const { turn, beat } = steps[step];
    const at = order.indexOf(beat);
    turns.forEach((t, i) => {
      const b = i < turn ? 3 : i > turn ? -1 : at;
      show(t, b >= 1);
      show(t.querySelector(".think"), b === 1);
      show(t.querySelector(".call"), b >= 2);
      show(t.querySelector(".run"), b === 2);
      show(t.querySelector(".out"), b >= 3);
      show(t.querySelector(".reply"), b >= 3);
    });
    typed.textContent = beat === "typing" ? turns[turn].dataset.prompt.slice(0, Math.floor(ms / TYPE)) : "";
  };
  let visible = false;
  new IntersectionObserver(([e]) => (visible = e.isIntersecting)).observe(session);
  let step = 0, ms = 0, last = performance.now(), view = "";
  draw(0, 0);
  requestAnimationFrame(function tick(now) {
    const dt = now - last;
    last = now;
    if (visible && !document.hidden) {
      ms += dt;
      if (ms >= steps[step].ms) {
        ms = 0;
        step = (step + 1) % steps.length;
      }
      // Draw again only on a new beat or a new character.
      const v = step + ":" + (steps[step].beat === "typing" ? Math.floor(ms / TYPE) : "");
      if (v !== view) {
        view = v;
        draw(step, ms);
      }
    }
    requestAnimationFrame(tick);
  });
}
