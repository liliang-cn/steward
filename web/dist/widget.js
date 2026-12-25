// Puts the assistant into another web page:
//
//   <script src="https://assistant.example.com/widget.js" defer></script>
//
// adds a button in the corner that opens the chat. Optional attributes:
//
//   data-label="Ask support"   the button's text for screen readers and its tooltip
//   data-color="#0d666d"       the button's colour
//   data-position="left"       the other corner
//   data-target="#assistant"   no button: fill this element with the chat instead
//
// The chat is a frame served by the assistant, so this page cannot read it and the
// assistant cannot read this page. The assistant has to allow this page's address.
(() => {
  const script = document.currentScript;
  if (!script || !script.src) return;
  const home = new URL("./", script.src);
  const { label = "Assistant", color, position, target } = script.dataset;

  function frame() {
    const f = document.createElement("iframe");
    f.src = home.href;
    f.title = label;
    f.allow = "clipboard-write";
    f.referrerPolicy = "no-referrer";
    return f;
  }

  function inline() {
    const box = document.querySelector(target);
    if (!box) {
      console.error(`assistant widget: nothing on this page matches ${target}`);
      return;
    }
    const f = frame();
    f.style.cssText = "display:block;width:100%;height:100%;border:0";
    box.append(f);
  }

  const css = `
    :host { all: initial; }
    button {
      position: fixed; bottom: 16px; right: 16px; z-index: 2147483001;
      width: 56px; height: 56px; padding: 0; border: 0; border-radius: 50%;
      display: grid; place-items: center; cursor: pointer;
      background: var(--color, #0d666d); color: #fff; box-shadow: 0 2px 10px rgb(0 0 0 / .28);
    }
    button:focus-visible { outline: 3px solid #fff; box-shadow: 0 0 0 6px var(--color, #0d666d); }
    svg { width: 26px; height: 26px; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }
    iframe {
      position: fixed; bottom: 84px; right: 16px; z-index: 2147483000;
      width: min(420px, calc(100vw - 32px)); height: min(680px, calc(100vh - 100px));
      border: 1px solid rgb(128 128 128 / .4); border-radius: 12px; background: Canvas;
      box-shadow: 0 8px 32px rgb(0 0 0 / .24);
    }
    .left button, .left iframe { right: auto; left: 16px; }
    [hidden] { display: none; }
    @media print { button, iframe { display: none; } }
  `;
  const icons = {
    open: "M21 11.5a8.4 8.4 0 0 1-12.3 7.4L3 21l2.1-5.7A8.4 8.4 0 1 1 21 11.5z",
    close: "M6 6l12 12M18 6L6 18",
  };

  function corner() {
    const host = document.createElement("div");
    const root = host.attachShadow({ mode: "open" });
    // Not a <style>: a page's Content-Security-Policy may refuse those.
    const sheet = new CSSStyleSheet();
    sheet.replaceSync(css);
    root.adoptedStyleSheets = [sheet];
    if (color) host.style.setProperty("--color", color);

    const wrap = document.createElement("div");
    if (position === "left") wrap.className = "left";
    const button = document.createElement("button");
    button.type = "button";
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("aria-hidden", "true");
    const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
    svg.append(path);
    button.append(svg);
    wrap.append(button);
    root.append(wrap);

    let f = null; // loaded when first opened, and then kept with its chat

    function show(open) {
      if (open && !f) {
        f = frame();
        wrap.append(f);
      }
      if (f) f.hidden = !open;
      const text = open ? `Close ${label}` : label;
      button.setAttribute("aria-label", text);
      button.title = text;
      button.setAttribute("aria-expanded", String(open));
      path.setAttribute("d", open ? icons.close : icons.open);
      if (open) f.focus();
    }
    const opened = () => f !== null && !f.hidden;
    function close() {
      show(false);
      button.focus();
    }

    button.addEventListener("click", () => show(!opened()));
    root.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && opened()) close();
    });
    window.addEventListener("message", (e) => {
      if (f && e.source === f.contentWindow && e.origin === home.origin && e.data === "assistant:close" && opened()) close();
    });
    show(false);
    document.body.append(host);
  }

  const start = target ? inline : corner;
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start);
  else start();
})();
