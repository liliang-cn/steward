import { lazy, Suspense, useEffect, useState } from "react";
import { MessagesSquare, Search as SearchIcon, Network, Sun, Moon, LogOut, Loader2, Settings as SettingsIcon, ExternalLink, PanelLeftClose, PanelLeftOpen, Server } from "lucide-react";
import { Chat } from "@/components/Chat";
import { Search } from "@/components/Search";
import { Settings } from "@/components/Settings";
import { Systems } from "@/components/Systems";
import { api } from "@/lib/api";
import { call, type Summary, type SystemNames } from "@/lib/systems";
import { load, store } from "@/lib/store";
import { savedTheme, saveTheme, type Theme } from "@/lib/theme";
import { cn } from "@/lib/utils";

// The graph libraries are most of the download, and most visits do not need them.
const GraphView = lazy(() => import("@/components/GraphView").then((m) => ({ default: m.GraphView })));

type View = "chat" | "search" | "graph" | "systems" | "settings";
type NavItem = { id: View; label: string; icon: typeof MessagesSquare };
type Health = { domain: string; title: string; llm: boolean; user?: string; sign_out?: string; settings?: boolean; systems?: SystemNames | null };

const VIEWS: NavItem[] = [
  { id: "chat", label: "Chat", icon: MessagesSquare },
  { id: "search", label: "Search", icon: SearchIcon },
  { id: "graph", label: "Graph", icon: Network },
];

const SETTINGS: NavItem = { id: "settings", label: "Settings", icon: SettingsIcon };

// In a frame on another page (widget.js) there is only the chat. The settings stay
// out of reach there: a page around them could trick someone into clicking.
const framed = window.self !== window.top;

const SIDEBAR = "oss_sidebar";
const ABOUT = "oss_system";

export default function App() {
  const [view, setView] = useState<View>("chat");
  const [opened, setOpened] = useState<Set<View>>(() => new Set<View>(["chat"]));
  const [health, setHealth] = useState<Health | null>(null);
  const [offline, setOffline] = useState(false);
  const [narrow, setNarrow] = useState(() => load(SIDEBAR) === "narrow");
  const [systems, setSystems] = useState<Summary[]>([]);
  const [system, setSystem] = useState(""); // open in its own view
  const [about, setAbout] = useState(() => load(ABOUT) || ""); // the chat's
  const [starter, setStarter] = useState({ text: "", n: 0 });
  const [theme, setTheme] = useState<Theme>(savedTheme);

  function loadHealth() {
    api("/api/healthz")
      .then((r) => r.json())
      .then((h: Health) => {
        setHealth(h);
        setOffline(false);
        if (h?.title) document.title = h.title;
      })
      .catch(() => setOffline(true));
  }
  useEffect(loadHealth, []);

  useEffect(() => {
    if (!framed) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") window.parent.postMessage("assistant:close", "*");
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const names = health?.systems || null;
  function loadSystems() {
    call<{ systems: Summary[] }>("GET", "")
      .then((d) => setSystems(d.systems))
      .catch(() => {});
  }
  useEffect(() => {
    if (names) loadSystems();
  }, [!!names, view === "chat"]);

  function chooseAbout(id: string) {
    store(ABOUT, id);
    setAbout(id);
  }

  const nav: NavItem[] = [
    ...VIEWS,
    ...(names ? [{ id: "systems" as View, label: names.label, icon: Server }] : []),
    ...(health?.settings ? [SETTINGS] : []),
  ];

  function open(v: View) {
    setView(v);
    setOpened((o) => new Set(o).add(v));
  }

  function toggleTheme() {
    const next = theme === "dark" ? "light" : "dark";
    saveTheme(next);
    setTheme(next);
  }

  function toggleSidebar() {
    store(SIDEBAR, narrow ? "wide" : "narrow");
    setNarrow(!narrow);
  }

  const title = health?.title || "steward";
  const status = offline ? "Cannot reach the server" : health && !health.llm ? "Search only: no AI is set up" : "";

  const themeButton = (
    <button
      type="button"
      onClick={toggleTheme}
      aria-label={theme === "dark" ? "Use the light theme" : "Use the dark theme"}
      className="flex h-11 w-11 items-center justify-center rounded-md text-muted-foreground hover:bg-secondary hover:text-foreground md:h-9 md:w-9"
    >
      {theme === "dark" ? <Sun className="h-[18px] w-[18px]" /> : <Moon className="h-[18px] w-[18px]" />}
    </button>
  );
  const signOut = health?.sign_out && (
    <form method="post" action={health.sign_out}>
      <button
        type="submit"
        aria-label="Sign out"
        title="Sign out"
        className="flex h-11 w-11 items-center justify-center rounded-md text-muted-foreground hover:bg-secondary hover:text-foreground md:h-9 md:w-9"
      >
        <LogOut className="h-[18px] w-[18px]" />
      </button>
    </form>
  );

  // Every view opened stays in the page, so that a chat, a report or a running
  // answer is still there after a look at another one.
  const pane = (id: View, content: React.ReactNode) =>
    opened.has(id) && (
      <section key={id} aria-label={nav.find((n) => n.id === id)?.label} className={cn("absolute inset-0", view !== id && "invisible")}>
        {content}
      </section>
    );

  return (
    <div className={cn("flex h-screen h-[100dvh] w-full flex-col", !framed && "md:flex-row")}>
      <header className={cn("flex shrink-0 items-center border-b border-border bg-card pl-[max(1rem,env(safe-area-inset-left))] pr-1 pt-[env(safe-area-inset-top)]", !framed && "md:hidden")}>
        <h1 className="min-w-0 flex-1 truncate text-[15px] font-semibold">{title}</h1>
        {framed && (
          <a
            href="/"
            target="_blank"
            rel="noreferrer"
            aria-label="Open the full page"
            title="Open the full page"
            className="flex h-11 w-11 items-center justify-center rounded-md text-muted-foreground hover:bg-secondary hover:text-foreground md:h-9 md:w-9"
          >
            <ExternalLink className="h-[18px] w-[18px]" />
          </a>
        )}
        {themeButton}
        {signOut}
      </header>

      {!framed && <aside className={cn("hidden shrink-0 flex-col border-r border-border bg-card transition-[width] duration-150 motion-reduce:transition-none md:flex", narrow ? "w-[60px]" : "w-56")}>
        <div className={cn("flex items-start pb-4 pt-4", narrow ? "justify-center" : "gap-2 pl-5 pr-3")}>
          {!narrow && <h1 className="min-w-0 flex-1 pt-1.5 text-[17px] font-semibold leading-snug">{title}</h1>}
          <button
            type="button"
            onClick={toggleSidebar}
            aria-expanded={!narrow}
            aria-label={narrow ? "Open the sidebar" : "Close the sidebar"}
            title={narrow ? "Open the sidebar" : "Close the sidebar"}
            className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-secondary hover:text-foreground"
          >
            {narrow ? <PanelLeftOpen className="h-[18px] w-[18px]" /> : <PanelLeftClose className="h-[18px] w-[18px]" />}
          </button>
        </div>
        <nav className="flex flex-col gap-0.5 px-3">
          {nav.map((n) => (
            <button
              key={n.id}
              type="button"
              onClick={() => open(n.id)}
              aria-current={view === n.id ? "page" : undefined}
              aria-label={n.label}
              title={narrow ? n.label : undefined}
              className={cn(
                "flex h-10 items-center gap-3 overflow-hidden rounded-md px-[9px] text-[15px]",
                view === n.id ? "bg-secondary font-medium text-foreground" : "text-muted-foreground hover:bg-secondary/60 hover:text-foreground"
              )}
            >
              <n.icon className={cn("h-[18px] w-[18px] shrink-0", view === n.id && "text-primary")} />
              {!narrow && n.label}
            </button>
          ))}
        </nav>
        <div className={cn("mt-auto flex items-center border-t border-border py-2", narrow ? "flex-col gap-0.5" : "pl-5 pr-2")}>
          {!narrow && <span className="min-w-0 flex-1 truncate text-sm text-muted-foreground">{health?.user}</span>}
          {themeButton}
          {signOut}
        </div>
      </aside>}

      <main className="flex min-h-0 min-w-0 flex-1 flex-col">
        {status && <p role="status" className="border-b border-border bg-card px-4 py-2 text-center text-sm text-destructive">{status}</p>}
        <div className="relative min-h-0 flex-1">
          {pane("chat", <Chat
              title={title}
              names={names}
              systems={systems}
              about={systems.some((s) => s.id === about) ? about : ""}
              onAbout={chooseAbout}
              onAdd={framed ? undefined : () => { setSystem(""); open("systems"); }}
              starter={starter}
            />)}
          {pane("search", <Search />)}
          {names && pane(
            "systems",
            <Systems
              names={names}
              active={view === "systems"}
              selected={system}
              onSelect={setSystem}
              onChanged={loadSystems}
              onAsk={(id, start) => {
                chooseAbout(id);
                setStarter((s) => ({ text: start || "", n: s.n + 1 }));
                open("chat");
              }}
            />
          )}
          {pane("settings", <Settings onSaved={loadHealth} />)}
          {pane(
            "graph",
            <Suspense fallback={<div className="flex h-full items-center justify-center"><Loader2 className="h-5 w-5 animate-spin text-muted-foreground" /></div>}>
              <GraphView theme={theme} />
            </Suspense>
          )}
        </div>
      </main>

      {!framed && <nav className="flex shrink-0 border-t border-border bg-card pb-[env(safe-area-inset-bottom)] md:hidden">
        {nav.map((n) => (
          <button
            key={n.id}
            type="button"
            onClick={() => open(n.id)}
            aria-current={view === n.id ? "page" : undefined}
            className={cn("flex h-14 flex-1 flex-col items-center justify-center gap-1 text-xs", view === n.id ? "font-medium text-primary" : "text-muted-foreground")}
          >
            <n.icon className="h-5 w-5" />
            {n.label}
          </button>
        ))}
      </nav>}
    </div>
  );
}
