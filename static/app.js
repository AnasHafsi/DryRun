const themeButton = document.getElementById("theme");
if (themeButton) {
  const root = document.documentElement;
  const systemDark = matchMedia("(prefers-color-scheme: dark)");
  const current = () => root.dataset.theme || (systemDark.matches ? "dark" : "light");
  const show = () => {
    const dark = current() === "dark";
    themeButton.textContent = dark ? "☀" : "☾";
    themeButton.title = dark ? "Switch to light mode" : "Switch to dark mode";
    document.querySelector('meta[name="theme-color"]').content = dark ? "#0d1522" : "#f4f6f9";
  };
  themeButton.addEventListener("click", () => {
    const next = current() === "dark" ? "light" : "dark";
    if (!matchMedia("(prefers-reduced-motion: reduce)").matches) {
      root.classList.add("theme-fade");
      setTimeout(() => root.classList.remove("theme-fade"), 350);
    }
    root.dataset.theme = next;
    try { localStorage.setItem("theme", next); } catch (e) {}
    show();
  });
  systemDark.addEventListener("change", show);
  show();
}

const timer = document.getElementById("timer");
if (timer) {
  const end = Date.now() + Number(timer.dataset.seconds) * 1000;
  // say "5 minutes left" and "1 minute left" once to screen readers, but not for a mark already passed
  const alertBox = document.getElementById("timer-alert");
  const said = new Set([5, 1].filter((m) => Number(timer.dataset.seconds) <= m * 60));
  const tick = () => {
    const left = Math.max(0, Math.round((end - Date.now()) / 1000));
    for (const m of [5, 1]) {
      if (left <= m * 60 && !said.has(m) && alertBox) {
        said.add(m);
        alertBox.textContent = `${m} ${m === 1 ? "minute" : "minutes"} left`;
      }
    }
    timer.textContent = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")} left`;
    timer.classList.toggle("low", left < 300);
    // the server grades an expired exam on the next load
    if (left === 0) location.reload();
    else setTimeout(tick, 1000);
  };
  tick();
}

document.addEventListener("submit", (event) => {
  const message = event.target.dataset.confirm;
  if (message && !window.confirm(message)) event.preventDefault();
});

// Move focus to the new content after each swap so keyboard and screen reader users keep their place.
document.addEventListener("htmx:afterSwap", (event) => {
  if (event.detail.target.id !== "card") return;
  const next = event.detail.target.querySelector("[data-focus]");
  if (next) next.focus({ preventScroll: true });
});

// Check answer stays disabled until something is chosen.
document.addEventListener("change", (event) => {
  const form = event.target.closest("form");
  const button = form && form.querySelector("button[data-needs-choice]");
  if (button) button.disabled = !form.querySelector("input[name=choice]:checked");
});

// Errors show in the page, not in a browser pop-up.
function showFormError(event, fallback) {
  const form = event.detail.elt.closest("form");
  const box = form && form.querySelector(".form-msg");
  if (!box) return;
  box.textContent = fallback;
  box.hidden = false;
}
document.addEventListener("htmx:responseError", (event) =>
  showFormError(event, event.detail.xhr.responseText || "Something went wrong. Try again."));
document.addEventListener("htmx:sendError", (event) =>
  showFormError(event, "No connection. Check your network and try again."));

// Desktop keyboard: A-D (or 1-9) pick an answer, Enter presses the main button.
document.addEventListener("keydown", (event) => {
  if (event.metaKey || event.ctrlKey || event.altKey || event.defaultPrevented) return;
  const target = event.target;
  if (target.closest("input[type=text], input[type=password], textarea, select, summary, [contenteditable]")) return;
  const inputs = document.querySelectorAll(".choices input");
  const letter = /^[a-d]$/i.test(event.key) ? event.key.toLowerCase().charCodeAt(0) - 97
    : /^[1-9]$/.test(event.key) ? Number(event.key) - 1 : -1;
  if (letter >= 0 && inputs[letter]) {
    inputs[letter].click();
    event.preventDefault();
  } else if (event.key === "Enter" && !target.closest("a, button")) {
    const button = document.querySelector(".dock .btn:not(:disabled):not(.quiet)");
    if (button) { button.click(); event.preventDefault(); }
  }
});

// The account menu closes with Escape, and when you tap elsewhere.
const menu = document.querySelector("details.menu");
if (menu) {
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && menu.open) {
      menu.open = false;
      menu.querySelector("summary").focus();
    }
  });
  document.addEventListener("click", (event) => {
    if (menu.open && !menu.contains(event.target)) menu.open = false;
  });
}
