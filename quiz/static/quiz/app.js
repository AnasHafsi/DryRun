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
  const tick = () => {
    const left = Math.max(0, Math.round((end - Date.now()) / 1000));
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
