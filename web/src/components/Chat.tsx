import { useEffect, useRef, useState } from "react";
import { ArrowUp, Check, ChevronRight, FileText, Loader2, Paperclip, Square, SquarePen, X, ChevronDown, Server } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/primitives";
import { LogReport, type Report } from "@/components/LogReport";
import { Markdown } from "@/components/Markdown";
import { api, apiError } from "@/lib/api";
import { MAX_FILES, prepare, release, type Attachment } from "@/lib/attach";
import { load, store } from "@/lib/store";
import { call, type Summary, type SystemNames } from "@/lib/systems";
import { cn } from "@/lib/utils";

type Tool = { name: string; args?: Record<string, unknown>; done: boolean; count: number };
type Msg = { role: "user" | "assistant"; content: string; tools: Tool[]; files?: Attachment[]; saved?: Saved[]; reports?: Report[]; system?: string; error?: string };
type Saved = { id: string; text: string; undone?: boolean };

const SESSION = "oss_session";

const argsKey = (args?: Record<string, unknown>) => JSON.stringify(args || {});

function newSession() {
  const id = "web-" + Math.random().toString(36).slice(2) + Date.now().toString(36);
  store(SESSION, id);
  return id;
}

// First short string value in the tool args, shown as a preview.
function argPreview(args?: Record<string, unknown>): string {
  for (const v of Object.values(args || {})) {
    if (typeof v === "string" && v.trim()) return v;
  }
  return "";
}

const toolLabel = (name: string) => name.replace(/_/g, " ");

// logs names the attached files that are analyzed before the question is asked.
const logs = (m?: Msg) => (m?.files || []).filter((a) => !a.preview).map((a) => a.file.name).join(", ");

// Steps is what the assistant looked up: one line, which opens into all of them.
function Steps({ tools, running }: { tools: Tool[]; running: boolean }) {
  const n = tools.reduce((sum, t) => sum + t.count, 0);
  const last = tools[tools.length - 1];
  return (
    <details className="group mb-3 text-sm text-muted-foreground">
      <summary className="flex min-h-[32px] cursor-pointer list-none items-center gap-1.5 [&::-webkit-details-marker]:hidden">
        <ChevronRight className="h-4 w-4 shrink-0 transition-transform group-open:rotate-90" />
        {running ? (
          <span className="min-w-0 truncate">
            {toolLabel(last.name)}
            {argPreview(last.args) && `: ${argPreview(last.args)}`}
          </span>
        ) : (
          <span>
            {n} {n === 1 ? "lookup" : "lookups"}
          </span>
        )}
      </summary>
      <ul className="ml-[7px] mt-1 space-y-1.5 border-l border-border pl-4">
        {tools.map((t, i) => (
          <li key={i} className="flex items-start gap-2">
            {t.done ? <Check className="mt-0.5 h-3.5 w-3.5 shrink-0" /> : <Loader2 className="mt-0.5 h-3.5 w-3.5 shrink-0 animate-spin" />}
            <span className="min-w-0 break-words">
              {toolLabel(t.name)}
              {argPreview(t.args) && `: ${argPreview(t.args)}`}
              {t.count > 1 && ` (${t.count} times)`}
            </span>
          </li>
        ))}
      </ul>
    </details>
  );
}

// question is the request for a question: JSON, or a form when it carries files.
function question(session: string, system: string, text: string, files: Attachment[]): RequestInit {
  if (!files.length) {
    return { headers: { "Content-Type": "application/json" }, body: JSON.stringify({ session_id: session, system, message: text }) };
  }
  const form = new FormData();
  form.append("session_id", session);
  form.append("system", system);
  form.append("message", text);
  for (const a of files) form.append("file", a.file, a.file.name);
  return { body: form };
}

// Files shows what is attached; with onRemove, before it is sent.
function Files({ list, onRemove }: { list: Attachment[]; onRemove?: (a: Attachment) => void }) {
  return (
    <ul className="flex flex-wrap gap-2">
      {list.map((a) => (
        <li key={a.id} className="flex h-11 max-w-full items-center gap-2 overflow-hidden rounded-md border border-border bg-card pl-1.5 text-sm">
          {a.preview ? <img src={a.preview} alt="" className="h-8 w-8 shrink-0 rounded object-cover" /> : <FileText className="ml-1 h-[18px] w-[18px] shrink-0 text-muted-foreground" />}
          <span className={cn("min-w-0 max-w-[14rem] truncate", !onRemove && "pr-2.5")}>{a.file.name}</span>
          {onRemove && (
            <button type="button" onClick={() => onRemove(a)} aria-label={`Remove ${a.file.name}`} className="flex h-11 w-9 shrink-0 items-center justify-center text-muted-foreground hover:text-foreground">
              <X className="h-4 w-4" />
            </button>
          )}
        </li>
      ))}
    </ul>
  );
}

type Props = {
  names: SystemNames | null; // of the systems a chat can be about; null when there are none
  systems: Summary[];
  about: string;
  onAbout: (id: string) => void;
  onAdd?: () => void;
  starter: { text: string; n: number }; // a new n starts a new chat, with text if any
};

const ADD = "+add";

export function Chat({ names, systems, about, onAbout, onAdd, starter }: Props) {
  const sid = useRef(load(SESSION) || newSession());
  const [messages, setMessages] = useState<Msg[]>([]);
  const [input, setInput] = useState("");
  const [files, setFiles] = useState<Attachment[]>([]);
  const [fileError, setFileError] = useState("");
  const [drag, setDrag] = useState(false);
  const [busy, setBusy] = useState(false);
  const listRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const abort = useRef<AbortController | null>(null);
  const follow = useRef(true); // keep the end in view until the reader scrolls up

  useEffect(() => {
    const el = listRef.current;
    if (el && follow.current) el.scrollTop = el.scrollHeight;
  }, [messages]);

  useEffect(() => {
    const el = inputRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
  }, [input]);

  // Apply a stream frame to the in-flight (last) assistant message.
  function patchLast(fn: (a: Msg) => Msg) {
    setMessages((m) => (m.length ? [...m.slice(0, -1), fn(m[m.length - 1])] : m));
  }

  function onFrame(f: any) {
    if (f.t === "text") {
      patchLast((a) => ({ ...a, content: a.content + (f.d || "") }));
    } else if (f.t === "reset") {
      // The server replaced what it streamed with the authoritative answer.
      patchLast((a) => ({ ...a, content: "" }));
    } else if (f.t === "tool") {
      // Collapse identical repeated calls (same tool + args) into one with a count.
      patchLast((a) => {
        const k = f.name + argsKey(f.args);
        const tools = a.tools.slice();
        const ex = tools.findIndex((t) => t.name + argsKey(t.args) === k);
        if (ex >= 0) tools[ex] = { ...tools[ex], count: tools[ex].count + 1, done: false };
        else tools.push({ name: f.name, args: f.args, done: false, count: 1 });
        return { ...a, tools };
      });
    } else if (f.t === "tool_result") {
      patchLast((a) => {
        const tools = a.tools.slice();
        for (let i = tools.length - 1; i >= 0; i--) {
          if (tools[i].name === f.name && !tools[i].done) {
            tools[i] = { ...tools[i], done: true };
            break;
          }
        }
        return { ...a, tools };
      });
    } else if (f.t === "report") {
      patchLast((a) => ({ ...a, reports: [...(a.reports || []), f.report] }));
    } else if (f.t === "about") {
      onAbout(f.id); // the question named it
      patchLast((a) => ({ ...a, system: f.id }));
    } else if (f.t === "saved") {
      patchLast((a) => ({ ...a, saved: [...(a.saved || []), { id: f.id, text: f.d }] }));
    } else if (f.t === "error") {
      patchLast((a) => ({ ...a, error: String(f.d) }));
    }
  }

  async function add(list: File[]) {
    if (!list.length) return;
    setFileError(files.length + list.length > MAX_FILES ? `Attach at most ${MAX_FILES} files to one question.` : "");
    for (const f of list.slice(0, MAX_FILES - files.length)) {
      try {
        const a = await prepare(f);
        setFiles((all) => [...all, a].slice(0, MAX_FILES));
      } catch (e: any) {
        setFileError(e?.message || String(e));
      }
    }
    inputRef.current?.focus();
  }

  function remove(a: Attachment) {
    release([a]);
    setFileError("");
    setFiles((all) => all.filter((x) => x.id !== a.id));
  }

  // A chat stays with one system: its history must not end up in another one's.
  function choose(id: string) {
    if (id === ADD) return onAdd?.();
    if (messages.length > 0) startOver();
    onAbout(id);
  }

  const started = useRef(starter.n);
  useEffect(() => {
    if (starter.n === started.current || busy) return;
    started.current = starter.n;
    if (messages.length > 0) startOver();
    if (starter.text) send(starter.text);
  }, [starter.n, busy]);

  async function undo(msg: number, note: Saved, system: string) {
    try {
      await call("DELETE", `/${system}/notes/${note.id}`);
    } catch {
      return;
    }
    setMessages((all) => all.map((m, i) => (i === msg ? { ...m, saved: m.saved?.map((s) => (s.id === note.id ? { ...s, undone: true } : s)) } : m)));
  }

  async function send(given?: string) {
    const text = given ?? input.trim();
    const attached = given ? [] : files;
    if ((!text && !attached.length) || busy) return;
    const stop = new AbortController();
    abort.current = stop;
    follow.current = true;
    if (!given) {
      setInput("");
      setFiles([]);
    }
    setFileError("");
    setBusy(true);
    setMessages((m) => [...m, { role: "user", content: text, tools: [], files: attached }, { role: "assistant", content: "", tools: [], system: about }]);

    try {
      const res = await api("/api/chat/stream", {
        method: "POST",
        ...question(sid.current, about, text, attached),
        signal: stop.signal,
      });
      if (!res.ok) {
        // Nothing was asked: give the question back, to be changed and sent again.
        setInput((now) => now || text);
        setFiles((now) => (now.length ? now : attached));
        throw new Error(await apiError(res));
      }
      if (!res.body) throw new Error("no stream");
      const reader = res.body.getReader();
      const dec = new TextDecoder();
      let buf = "";
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        let nl: number;
        while ((nl = buf.indexOf("\n")) >= 0) {
          const line = buf.slice(0, nl).trim();
          buf = buf.slice(nl + 1);
          if (!line) continue;
          let f: any;
          try {
            f = JSON.parse(line);
          } catch {
            continue;
          }
          onFrame(f);
        }
      }
    } catch (e: any) {
      patchLast((a) => ({ ...a, error: stop.signal.aborted ? "Stopped." : e?.message || String(e) }));
    } finally {
      // Any tool still running is finished once the stream closes.
      patchLast((a) => ({ ...a, tools: a.tools.map((t) => ({ ...t, done: true })) }));
      setBusy(false);
    }
  }

  function startOver() {
    sid.current = newSession();
    for (const m of messages) release(m.files || []);
    setMessages([]);
    inputRef.current?.focus();
  }

  function onKey(e: React.KeyboardEvent) {
    // Enter also confirms a word in an input method, and is the only way to a new
    // line on a touch keyboard.
    if (e.key !== "Enter" || e.shiftKey || e.nativeEvent.isComposing) return;
    if (window.matchMedia("(pointer: coarse)").matches) return;
    e.preventDefault();
    send();
  }

  return (
    <div
      className="relative flex h-full flex-col"
      onDragOver={(e) => {
        if (!e.dataTransfer.types.includes("Files")) return;
        e.preventDefault();
        setDrag(true);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDrag(false);
      }}
      onDrop={(e) => {
        if (!e.dataTransfer.files.length) return;
        e.preventDefault();
        setDrag(false);
        add(Array.from(e.dataTransfer.files));
      }}
    >
      {drag && (
        <div className="pointer-events-none absolute inset-3 z-10 flex items-center justify-center rounded-lg border-2 border-dashed border-primary bg-card/90 font-medium">
          Drop a log or a picture
        </div>
      )}
      <div
        ref={listRef}
        onScroll={(e) => {
          const el = e.currentTarget;
          follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 60;
        }}
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain"
      >
        {messages.length === 0 ? (
          <div className="mx-auto flex h-full max-w-[46rem] flex-col justify-end px-4 pb-6 md:justify-center md:px-6">
            <h2 className="text-balance text-2xl font-semibold tracking-tight md:text-[28px]">What do you need to find out?</h2>
            <Button type="button" variant="outline" onClick={() => fileRef.current?.click()} className="mt-5 self-start">
              <Paperclip className="h-4 w-4" /> Analyze a log or support bundle
            </Button>
          </div>
        ) : (
          <div className="mx-auto max-w-[46rem] space-y-6 px-4 py-6 md:px-6">
            {messages.map((m, i) => {
              const running = busy && i === messages.length - 1;
              return m.role === "user" ? (
                <div key={i} className="flex flex-col items-end gap-2">
                  {m.files && m.files.length > 0 && <Files list={m.files} />}
                  {m.content && <div className="max-w-[88%] whitespace-pre-wrap break-words rounded-lg bg-secondary px-3.5 py-2.5 text-[15px] leading-relaxed">{m.content}</div>}
                </div>
              ) : (
                <div key={i}>
                  {m.reports?.map((r, j) => <LogReport key={j} r={r} />)}
                  {m.tools.length > 0 && <Steps tools={m.tools} running={running && !m.content} />}
                  {m.content && <Markdown>{m.content}</Markdown>}
                  {running && !m.content && (
                    <div className="flex items-center gap-2.5 text-sm text-muted-foreground">
                      <Dots />
                      {!m.reports && !m.tools.length && logs(messages[i - 1]) && <span className="min-w-0 truncate">Reading {logs(messages[i - 1])}</span>}
                    </div>
                  )}
                  {m.saved && m.saved.length > 0 && (
                    <ul className="mt-3 space-y-1 text-sm text-muted-foreground">
                      {m.saved.map((n) => (
                        <li key={n.id} className="flex items-start gap-2">
                          <Check className="mt-0.5 h-4 w-4 shrink-0 text-primary" />
                          <span className={cn("min-w-0 break-words", n.undone && "line-through")}>Saved: {n.text}</span>
                          {!n.undone && (
                            <button type="button" onClick={() => undo(i, n, m.system || "")} className="shrink-0 font-medium text-primary hover:underline">
                              Undo
                            </button>
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                  {m.error && <p className="mt-2 text-sm text-destructive">{m.error}</p>}
                </div>
              );
            })}
          </div>
        )}
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          send();
        }}
        className="mx-auto w-full max-w-[46rem] shrink-0 space-y-2 px-3 pb-3 pt-1 md:px-6 md:pb-6"
      >
        {files.length > 0 && <Files list={files} onRemove={remove} />}
        {files.some((a) => a.preview) && (
          <p className="text-[13px] text-muted-foreground">Pictures go to the AI service as they are, with any names in them. Names in logs are hidden.</p>
        )}
        {fileError && <p role="alert" className="text-sm text-destructive">{fileError}</p>}
        <div className="rounded-xl border border-input bg-card p-1.5 focus-within:border-ring focus-within:ring-1 focus-within:ring-ring">
          <input
            ref={fileRef}
            type="file"
            multiple
            hidden
            onChange={(e) => {
              const list = Array.from(e.target.files || []);
              e.target.value = ""; // so that the same file can be chosen again
              add(list);
            }}
          />
          <Textarea
            ref={inputRef}
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={onKey}
            onPaste={(e) => {
              const list = Array.from(e.clipboardData.files);
              if (!list.length) return;
              e.preventDefault();
              add(list);
            }}
            aria-label="Your question"
            placeholder="Ask a question"
            rows={1}
            className="block max-h-40 w-full px-2.5 focus-visible:outline-none"
          />
          <div className="flex items-center gap-0.5">
            {messages.length > 0 && (
              <Button type="button" variant="ghost" size="icon" disabled={busy} onClick={() => startOver()} aria-label="New chat" title="New chat" className="shrink-0">
                <SquarePen className="h-[18px] w-[18px]" />
              </Button>
            )}
            <Button type="button" variant="ghost" size="icon" disabled={files.length >= MAX_FILES} onClick={() => fileRef.current?.click()} aria-label="Attach a log or a picture" title="Attach a log or a picture" className="shrink-0">
              <Paperclip className="h-[18px] w-[18px]" />
            </Button>
            {names && (
              // The browser's own list, which works everywhere, under a button that looks like the others.
              <div
                className={cn(
                  "relative flex h-9 min-w-0 items-center gap-1.5 rounded-md px-2.5 text-sm font-medium focus-within:ring-2 focus-within:ring-ring",
                  about ? "bg-secondary text-foreground" : "text-muted-foreground",
                  busy ? "opacity-50" : "hover:bg-secondary hover:text-foreground",
                )}
              >
                <Server className={cn("h-4 w-4 shrink-0", about && "text-primary")} />
                <span className="truncate">{systems.find((s) => s.id === about)?.name || `Choose a ${names.singular}`}</span>
                <ChevronDown className="h-3.5 w-3.5 shrink-0 opacity-70" />
                <select
                  id="chat-system"
                  aria-label={`The ${names.singular} this chat is about`}
                  title={`The ${names.singular} this chat is about`}
                  value={about}
                  disabled={busy}
                  onChange={(e) => choose(e.target.value)}
                  className="absolute inset-0 h-full w-full cursor-pointer appearance-none text-base opacity-0 disabled:cursor-default md:text-sm"
                >
                  <option value="">No {names.singular}</option>
                  {systems.map((s) => (
                    <option key={s.id} value={s.id}>{s.name}</option>
                  ))}
                  {onAdd && <option value={ADD}>Add a {names.singular}…</option>}
                </select>
              </div>
            )}
            <span className="flex-1" />
            {busy ? (
              <Button type="button" variant="ghost" size="icon" onClick={() => abort.current?.abort()} aria-label="Stop" title="Stop" className="shrink-0">
                <Square className="h-4 w-4 fill-current" />
              </Button>
            ) : (
              <Button type="submit" size="icon" disabled={!input.trim() && !files.length} aria-label="Send" title="Send" className="shrink-0">
                <ArrowUp className="h-5 w-5" />
              </Button>
            )}
          </div>
        </div>
      </form>
    </div>
  );
}

function Dots() {
  return (
    <span role="status" aria-label="Working" className="inline-flex gap-1 py-2 text-muted-foreground">
      <span className="typing-dot h-1.5 w-1.5 rounded-full bg-current" />
      <span className="typing-dot h-1.5 w-1.5 rounded-full bg-current" style={{ animationDelay: "0.2s" }} />
      <span className="typing-dot h-1.5 w-1.5 rounded-full bg-current" style={{ animationDelay: "0.4s" }} />
    </span>
  );
}
