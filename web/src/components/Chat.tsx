import { useEffect, useRef, useState } from "react";
import { ArrowUp, Check, ChevronRight, Loader2, Square, SquarePen } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/primitives";
import { Markdown } from "@/components/Markdown";
import { api, apiError } from "@/lib/api";

type Tool = { name: string; args?: Record<string, unknown>; done: boolean; count: number };
type Msg = { role: "user" | "assistant"; content: string; tools: Tool[]; error?: string };

const SESSION = "oss_session";

const argsKey = (args?: Record<string, unknown>) => JSON.stringify(args || {});

function newSession() {
  const id = "web-" + Math.random().toString(36).slice(2) + Date.now().toString(36);
  localStorage.setItem(SESSION, id);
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

export function Chat({ title }: { title: string }) {
  const sid = useRef(localStorage.getItem(SESSION) || newSession());
  const [messages, setMessages] = useState<Msg[]>([]);
  const [input, setInput] = useState("");
  const [busy, setBusy] = useState(false);
  const listRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);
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
    } else if (f.t === "error") {
      patchLast((a) => ({ ...a, error: String(f.d) }));
    }
  }

  async function send() {
    const text = input.trim();
    if (!text || busy) return;
    const stop = new AbortController();
    abort.current = stop;
    follow.current = true;
    setInput("");
    setBusy(true);
    setMessages((m) => [...m, { role: "user", content: text, tools: [] }, { role: "assistant", content: "", tools: [] }]);

    try {
      const res = await api("/api/chat/stream", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ session_id: sid.current, message: text }),
        signal: stop.signal,
      });
      if (!res.ok) throw new Error(await apiError(res));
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
    <div className="flex h-full flex-col">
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
            <p className="mt-2 max-w-[34rem] text-[15px] leading-relaxed text-muted-foreground">
              {title} answers from the documentation it was given and names its sources. Follow-up questions remember this chat.
            </p>
          </div>
        ) : (
          <div className="mx-auto max-w-[46rem] space-y-6 px-4 py-6 md:px-6">
            {messages.map((m, i) => {
              const running = busy && i === messages.length - 1;
              return m.role === "user" ? (
                <div key={i} className="flex justify-end">
                  <div className="max-w-[88%] whitespace-pre-wrap break-words rounded-lg bg-secondary px-3.5 py-2.5 text-[15px] leading-relaxed">{m.content}</div>
                </div>
              ) : (
                <div key={i}>
                  {m.tools.length > 0 && <Steps tools={m.tools} running={running && !m.content} />}
                  {m.content && <Markdown>{m.content}</Markdown>}
                  {running && !m.content && <Dots />}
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
        className="mx-auto flex w-full max-w-[46rem] shrink-0 items-end gap-2 px-3 pb-3 pt-1 md:px-6 md:pb-6"
      >
        {messages.length > 0 && (
          <Button type="button" variant="outline" size="icon" disabled={busy} onClick={startOver} aria-label="New chat" title="New chat" className="mb-[3px] md:mb-[5px]">
            <SquarePen className="h-[18px] w-[18px]" />
          </Button>
        )}
        <div className="flex min-w-0 flex-1 items-end rounded-lg border border-input bg-card p-[2px] focus-within:border-ring focus-within:ring-1 focus-within:ring-ring">
          <Textarea
            ref={inputRef}
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={onKey}
            aria-label="Your question"
            placeholder="Ask a question"
            rows={1}
            className="max-h-40 focus-visible:outline-none"
          />
          {busy ? (
            <Button type="button" variant="ghost" size="icon" onClick={() => abort.current?.abort()} aria-label="Stop" title="Stop">
              <Square className="h-4 w-4 fill-current" />
            </Button>
          ) : (
            <Button type="submit" size="icon" disabled={!input.trim()} aria-label="Send" title="Send">
              <ArrowUp className="h-5 w-5" />
            </Button>
          )}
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
