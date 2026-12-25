import { lazy, Suspense, useEffect, useState } from "react";
import { MessagesSquare, ScrollText, Search as SearchIcon, Network, Sun, Moon, LogOut, Loader2 } from "lucide-react";
import { Chat } from "@/components/Chat";
import { LogAnalysis } from "@/components/LogAnalysis";
import { Search } from "@/components/Search";
import { api } from "@/lib/api";
import { savedTheme, saveTheme, type Theme } from "@/lib/theme";
import { cn } from "@/lib/utils";

// The graph libraries are most of the download, and most visits do not need them.
const GraphView = lazy(() => import("@/components/GraphView").then((m) => ({ default: m.GraphView })));

type View = "chat" | "logs" | "search" | "graph";
type Health = { domain: string; title: string; llm: boolean; user?: string; sign_out?: string };

const NAV: { id: View; label: string; icon: typeof MessagesSquare }[] = [
  { id: "chat", label: "Chat", icon: MessagesSquare },
  { id: "logs", label: "Logs", icon: ScrollText },
  { id: "search", label: "Search", icon: SearchIcon },
  { id: "graph", label: "Graph", icon: Network },
];

export default function App() {
  const [view, setView] = useState<View>("chat");
  const [opened, setOpened] = useState<Set<View>>(() => new Set<View>(["chat"]));
  const [health, setHealth] = useState<Health | null>(null);
  const [offline, setOffline] = useState(false);
  const [theme, setTheme] = useState<Theme>(savedTheme);

  useEffect(() => {
    api("/api/healthz")
      .then((r) => r.json())
      .then((h: Health) => {
        setHealth(h);
        if (h?.title) document.title = h.title;
      })
      .catch(() => setOffline(true));
  }, []);

  function open(v: View) {
    setView(v);
    setOpened((o) => new Set(o).add(v));
  }

  function toggleTheme() {
    const next = theme === "dark" ? "light" : "dark";
    saveTheme(next);
    setTheme(next);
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
      <section key={id} aria-label={NAV.find((n) => n.id === id)?.label} className={cn("absolute inset-0", view !== id && "invisible")}>
        {content}
      </section>
    );

  return (
    <div className="flex h-screen h-[100dvh] w-full flex-col md:flex-row">
      <header className="flex shrink-0 items-center border-b border-border bg-card pl-[max(1rem,env(safe-area-inset-left))] pr-1 pt-[env(safe-area-inset-top)] md:hidden">
        <h1 className="min-w-0 flex-1 truncate text-[15px] font-semibold">{title}</h1>
        {themeButton}
        {signOut}
      </header>

      <aside className="hidden w-56 shrink-0 flex-col border-r border-border bg-card md:flex">
        <h1 className="px-5 pb-5 pt-6 text-[17px] font-semibold leading-snug">{title}</h1>
        <nav className="flex flex-col gap-0.5 px-3">
          {NAV.map((n) => (
            <button
              key={n.id}
              type="button"
              onClick={() => open(n.id)}
              aria-current={view === n.id ? "page" : undefined}
              className={cn(
                "flex h-10 items-center gap-3 rounded-md px-3 text-[15px]",
                view === n.id ? "bg-secondary font-medium text-foreground" : "text-muted-foreground hover:bg-secondary/60 hover:text-foreground"
              )}
            >
              <n.icon className={cn("h-[18px] w-[18px]", view === n.id && "text-primary")} />
              {n.label}
            </button>
          ))}
        </nav>
        <div className="mt-auto flex items-center border-t border-border py-2 pl-5 pr-2">
          <span className="min-w-0 flex-1 truncate text-sm text-muted-foreground">{health?.user}</span>
          {themeButton}
          {signOut}
        </div>
      </aside>

      <main className="flex min-h-0 min-w-0 flex-1 flex-col">
        {status && <p role="status" className="border-b border-border bg-card px-4 py-2 text-center text-sm text-destructive">{status}</p>}
        <div className="relative min-h-0 flex-1">
          {pane("chat", <Chat title={title} />)}
          {pane("logs", <LogAnalysis />)}
          {pane("search", <Search />)}
          {pane(
            "graph",
            <Suspense fallback={<div className="flex h-full items-center justify-center"><Loader2 className="h-5 w-5 animate-spin text-muted-foreground" /></div>}>
              <GraphView theme={theme} />
            </Suspense>
          )}
        </div>
      </main>

      <nav className="flex shrink-0 border-t border-border bg-card pb-[env(safe-area-inset-bottom)] md:hidden">
        {NAV.map((n) => (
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
      </nav>
    </div>
  );
}
