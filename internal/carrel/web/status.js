// Times on the status page, in the reader's own time zone.
const two = (n) => String(n).padStart(2, "0");
for (const t of document.querySelectorAll("time[datetime]")) {
  const d = new Date(t.dateTime);
  t.textContent = `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}`;
}

// A meter's bar is as wide as its share; the page's policy allows no style
// attribute, and properties set through the CSSOM are allowed.
for (const i of document.querySelectorAll(".bar i[data-pct]")) i.style.width = `${i.dataset.pct}%`;
