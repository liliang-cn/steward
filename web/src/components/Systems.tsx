import { useCallback, useEffect, useState } from "react";
import { ArrowLeft, ChevronRight, Loader2, MessagesSquare, RefreshCw, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Badge, Input } from "@/components/ui/primitives";
import { call, CertificateError, sentence, when, type Certificate, type Copy, type Detail, type Event, type Snapshot, type Summary, type SystemNames } from "@/lib/systems";
import { cn } from "@/lib/utils";

type Props = {
  names: SystemNames;
  active: boolean; // on screen
  selected: string;
  onSelect: (id: string) => void;
  onChanged: () => void;
  onAsk: (id: string, start?: string) => void;
};

export function Systems({ names, active, selected, onSelect, onChanged, onAsk }: Props) {
  return (
    <div className="h-full overflow-y-auto overscroll-contain" key={selected}>
      <div className="mx-auto max-w-[64rem] px-4 py-6 md:px-6 md:py-8">
        {selected ? <One active={active} id={selected} names={names} onBack={() => onSelect("")} onChanged={onChanged} onAsk={onAsk} /> : <All active={active} names={names} onSelect={onSelect} onChanged={onChanged} />}
      </div>
    </div>
  );
}

function State({ s }: { s: Summary }) {
  if (s.error) return <Badge variant="danger">Check failed</Badge>;
  if (s.problems) return <Badge variant={s.errors ? "danger" : "warn"}>{s.problems === 1 ? "1 problem" : `${s.problems} problems`}</Badge>;
  if (s.connected) return <Badge>No problems</Badge>;
  return <Badge variant="muted">Not connected</Badge>;
}

function All({ active, names, onSelect, onChanged }: { active: boolean; names: SystemNames; onSelect: (id: string) => void; onChanged: () => void }) {
  const [list, setList] = useState<Summary[] | null>(null);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (active) call<{ systems: Summary[] }>("GET", "").then((d) => setList(d.systems)).catch((e) => setError(e.message));
  }, [active]);

  async function add(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const d = await call<Detail>("POST", "", { name });
      onChanged();
      onSelect(d.system.id);
    } catch (e: any) {
      setError(e.message);
      setBusy(false);
    }
  }

  return (
    <div className="space-y-8">
      <form onSubmit={add} className="max-w-[36rem]">
        <label htmlFor="sys-name" className="mb-1.5 block text-sm font-medium">
          Add a {names.singular}
        </label>
        <div className="flex gap-2">
          <Input id="sys-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} placeholder="Name" autoComplete="off" />
          <Button type="submit" disabled={busy || !name.trim()}>
            Add
          </Button>
        </div>
      </form>
      {error && <p role="alert" className="text-sm text-destructive">{sentence(error)}</p>}
      {!list && !error && <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />}
      {list && list.length === 0 && (
        <p className="max-w-[36rem] text-[15px] leading-relaxed text-muted-foreground">
          Nothing is saved yet. Add a {names.singular} to keep its setup, topology and notes. Everyone who signs in sees it.
        </p>
      )}
      {list && list.length > 0 && (
        <ul className="divide-y divide-border border-y border-border">
          {list.map((s) => (
            <li key={s.id}>
              <button type="button" onClick={() => onSelect(s.id)} className="flex min-h-[60px] w-full items-center gap-3 py-3 text-left hover:bg-secondary/50">
                <span className="min-w-0 flex-1">
                  <span className="block break-words font-medium">{s.name}</span>
                  {s.checked && <span className="mt-0.5 block text-sm text-muted-foreground">Checked {when(s.checked)}</span>}
                </span>
                <State s={s} />
                <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" />
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function One({ active, id, names, onBack, onChanged, onAsk }: { active: boolean; id: string; names: SystemNames; onBack: () => void; onChanged: () => void; onAsk: Props["onAsk"] }) {
  const [d, setD] = useState<Detail | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");

  const load = useCallback(() => {
    call<Detail>("GET", `/${id}`).then(setD).catch((e) => setError(e.message));
  }, [id]);
  // Again whenever it comes back on screen: a chat may have added to it.
  useEffect(() => {
    if (active) load();
  }, [active, load]);

  async function run(what: string, method: string, path: string, body?: unknown) {
    setBusy(what);
    setError("");
    try {
      setD(await call<Detail>(method, `/${id}${path}`, body));
      onChanged();
      return true;
    } catch (e: any) {
      setError(e.message);
      return false;
    } finally {
      setBusy("");
    }
  }

  const back = (
    <button type="button" onClick={onBack} className="-ml-1 inline-flex min-h-[44px] items-center gap-1.5 text-sm text-muted-foreground hover:text-foreground">
      <ArrowLeft className="h-4 w-4" /> {names.label}
    </button>
  );
  if (!d) {
    return (
      <>
        {back}
        {error ? <p role="alert" className="mt-4 text-destructive">{sentence(error)}</p> : <Loader2 className="mt-6 h-5 w-5 animate-spin text-muted-foreground" />}
      </>
    );
  }
  const s = d.system;
  const snap = s.snapshot;
  const sum = d.summary;

  return (
    <div className="space-y-9">
      <div>
        {back}
        <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-2">
          <h2 className="min-w-0 break-words text-2xl font-semibold tracking-tight">{s.name}</h2>
          <State s={sum} />
          <div className="flex w-full gap-2 sm:ml-auto sm:w-auto">
            {sum.connected && (
              <Button type="button" variant="outline" disabled={!!busy} onClick={() => run("check", "POST", "/check")}>
                {busy === "check" ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />} Check now
              </Button>
            )}
            {sum.known && (
              <Button type="button" onClick={() => onAsk(s.id)}>
                <MessagesSquare className="h-4 w-4" /> Ask about it
              </Button>
            )}
          </div>
        </div>
        {snap && <p className="mt-1.5 text-sm text-muted-foreground">As of {when(snap.taken)}{sum.connected && ". Checked every day."}</p>}
        {sum.error && <p className="mt-2 text-sm text-destructive">The last check failed: {sum.error}.</p>}
        {error && <p role="alert" className="mt-2 text-sm text-destructive">{sentence(error)}</p>}
      </div>

      {!sum.known && !sum.connected && (
        <section className="space-y-6">
          <div>
            <h3 className="text-lg font-semibold">Record its setup</h3>
            <p className="mt-1 max-w-[36rem] text-[15px] leading-relaxed text-muted-foreground">
              {d.may_connect
                ? "Connect it, and its setup and topology are read now and checked every day. If it cannot be reached from here, describe it in chat."
                : "Describe it in chat: the assistant asks for what it needs and saves your answers. An admin can connect it for a daily check."}
            </p>
          </div>
          {d.may_connect && <Connection d={d} onDone={(n) => { setD(n); onChanged(); }} />}
          <Button
            type="button"
            variant={d.may_connect ? "outline" : "default"}
            onClick={() => onAsk(s.id, `Help me record the setup of this ${names.singular}. Ask me for what you need, a few questions at a time, and save my answers.`)}
          >
            <MessagesSquare className="h-4 w-4" /> Describe it in chat
          </Button>
        </section>
      )}

      {snap?.problems && snap.problems.length > 0 && (
        <section>
          <h3 className="mb-2 text-lg font-semibold">Problems</h3>
          <ul className="space-y-2">
            {snap.problems.map((p, i) => (
              <li key={i} className="flex items-start gap-2.5 text-[15px]">
                <Badge variant={p.error ? "danger" : "warn"} className="mt-0.5">{p.error ? "Error" : "Warning"}</Badge>
                <span className="min-w-0 break-words">{p.text}</span>
              </li>
            ))}
          </ul>
        </section>
      )}

      {snap && <Topology snap={snap} />}

      <Notes d={d} busy={!!busy} run={run} />
      <History events={s.events || []} />

      {(sum.connected || sum.known) && d.may_connect && (
        <details className="group">
          <summary className="flex min-h-[44px] cursor-pointer list-none items-center gap-1.5 text-lg font-semibold [&::-webkit-details-marker]:hidden">
            <ChevronRight className="h-4 w-4 transition-transform group-open:rotate-90" /> Connection
          </summary>
          <div className="mt-3">
            <Connection d={d} onDone={(n) => { setD(n); onChanged(); }} />
          </div>
        </details>
      )}
      {d.may_delete && <Delete d={d} names={names} onDeleted={() => { onChanged(); onBack(); }} />}
    </div>
  );
}

function Topology({ snap }: { snap: Snapshot }) {
  const places = snap.places || [];
  const items = snap.items || [];
  const placed = items.filter((i) => i.on && i.on.length > 0);
  return (
    <>
      {snap.facts && snap.facts.length > 0 && (
        <section>
          <h3 className="mb-2 text-lg font-semibold">Setup</h3>
          <Facts list={snap.facts} />
        </section>
      )}
      {places.length > 0 && (
        <section>
          <h3 className="mb-3 text-lg font-semibold">Topology</h3>
          <ul className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {places.map((p) => (
              <li key={p.name} className="rounded-lg border border-border bg-card p-4">
                <div className="flex items-center justify-between gap-2">
                  <span className="min-w-0 break-all font-medium">{p.name}</span>
                  <Badge variant={p.ok ? "default" : "danger"}>{p.state}</Badge>
                </div>
                {p.facts && <div className="mt-2.5"><Facts list={p.facts} small /></div>}
              </li>
            ))}
          </ul>
          {placed.length > 0 && (
            <div className="mt-5 overflow-x-auto">
              <table className="w-full border-collapse text-sm">
                <thead>
                  <tr>
                    <th className="sticky left-0 bg-background py-2 pr-4 text-left font-medium" />
                    {places.map((p) => (
                      <th key={p.name} className="border-b border-input px-3 py-2 text-left font-medium">{p.name}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {placed.map((i) => (
                    <tr key={i.name}>
                      <th scope="row" className="sticky left-0 max-w-[12rem] border-b border-border bg-background py-2 pr-4 text-left align-top font-normal">
                        <span className="block break-all">{i.name}</span>
                        {i.facts && <span className="block text-[13px] text-muted-foreground">{i.facts.map((f) => `${f.name} ${f.value}`).join(", ")}</span>}
                      </th>
                      {places.map((p) => (
                        <td key={p.name} className="border-b border-border px-3 py-2 align-top">
                          <Cell c={i.on!.find((c) => c.place === p.name)} />
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}
      {(snap.tables || []).map((t) => (
        <section key={t.title}>
          <h3 className="mb-1 text-lg font-semibold">{t.title}</h3>
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-sm">
              <thead>
                <tr>{t.columns.map((c) => <th key={c} className="whitespace-nowrap border-b border-input py-2 pr-4 text-left font-medium">{c}</th>)}</tr>
              </thead>
              <tbody>
                {t.rows.map((r, i) => (
                  <tr key={i}>{r.map((v, j) => <td key={j} className="border-b border-border py-2 pr-4 align-top">{v}</td>)}</tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ))}
    </>
  );
}

function Cell({ c }: { c?: Copy }) {
  if (!c) return null;
  return (
    <>
      <span className={cn("block whitespace-nowrap", !c.ok && "font-medium text-destructive")}>{c.state}</span>
      {c.active && <span className="block text-[13px] font-medium text-primary">In use</span>}
    </>
  );
}

function Facts({ list, small }: { list: { name: string; value: string }[]; small?: boolean }) {
  return (
    <dl className={cn("grid grid-cols-[auto_1fr] gap-x-4 gap-y-1", small ? "text-[13px]" : "text-[15px]")}>
      {list.map((f) => (
        <div key={f.name} className="contents">
          <dt className="text-muted-foreground">{f.name}</dt>
          <dd className="min-w-0 break-words">{f.value}</dd>
        </div>
      ))}
    </dl>
  );
}

function Notes({ d, busy, run }: { d: Detail; busy: boolean; run: (what: string, method: string, path: string, body?: unknown) => Promise<boolean> }) {
  const [text, setText] = useState("");
  const notes = d.system.notes || [];
  return (
    <section>
      <h3 className="mb-1 text-lg font-semibold">Notes</h3>
      <p className="mb-3 text-sm text-muted-foreground">What you tell the assistant in a chat about it is saved here too.</p>
      {notes.length > 0 && (
        <ul className="mb-3 divide-y divide-border border-y border-border">
          {notes.map((n) => (
            <li key={n.id} className="flex items-start gap-2 py-2.5">
              <div className="min-w-0 flex-1">
                <p className="break-words text-[15px]">{n.text}</p>
                <p className="mt-0.5 text-[13px] text-muted-foreground">
                  {[n.by, when(n.at), n.chat && "from a chat"].filter(Boolean).join(", ")}
                </p>
              </div>
              <button type="button" disabled={busy} onClick={() => run("note", "DELETE", `/notes/${n.id}`)} aria-label={`Delete the note: ${n.text}`} className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-secondary hover:text-foreground">
                <X className="h-4 w-4" />
              </button>
            </li>
          ))}
        </ul>
      )}
      <form
        onSubmit={async (e) => {
          e.preventDefault();
          if (await run("note", "POST", "/notes", { text })) setText("");
        }}
        className="flex max-w-[36rem] gap-2"
      >
        <Input value={text} onChange={(e) => setText(e.target.value)} maxLength={600} aria-label="New note" placeholder="Add a note" />
        <Button type="submit" variant="outline" disabled={busy || !text.trim()}>Add</Button>
      </form>
    </section>
  );
}

function History({ events }: { events: Event[] }) {
  const [all, setAll] = useState(false);
  if (!events.length) return null;
  const line = (e: Event) => {
    if (!e.check) return `${e.by || "Someone"} ${e.what}`;
    if (e.error) return `Check failed${(e.tries || 1) > 1 ? ` ${e.tries} times` : ""}: ${e.error}`;
    return e.changes?.length ? "Changed since the check before" : "Checked, nothing changed";
  };
  return (
    <section>
      <h3 className="mb-2 text-lg font-semibold">History</h3>
      <ol className="space-y-3">
        {events.slice(0, all ? events.length : 8).map((e, i) => (
          <li key={i} className="text-[15px]">
            <span className={cn(e.error && "text-destructive")}>{line(e)}</span>
            <span className="ml-2 text-[13px] text-muted-foreground">{when(e.at)}</span>
            {e.changes && e.changes.length > 0 && (
              <ul className="mt-1 list-disc space-y-0.5 pl-5 text-sm text-muted-foreground">
                {e.changes.map((c, j) => <li key={j} className="break-words">{c}</li>)}
              </ul>
            )}
          </li>
        ))}
      </ol>
      {!all && events.length > 8 && (
        <button type="button" onClick={() => setAll(true)} className="mt-1 min-h-[44px] text-sm font-medium text-primary hover:underline">Show all</button>
      )}
    </section>
  );
}

function Connection({ d, onDone }: { d: Detail; onDone: (d: Detail) => void }) {
  const [address, setAddress] = useState(d.system.address || "");
  const [token, setToken] = useState("");
  const [cert, setCert] = useState<Certificate | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const id = d.system.id;
  const connected = !!d.system.address;

  async function go(accept: string) {
    setBusy(true);
    setError("");
    setCert(null);
    try {
      const n = await call<Detail>("PUT", `/${id}/connection`, { address, token, accept });
      setToken("");
      onDone(n);
    } catch (e: any) {
      if (e instanceof CertificateError) setCert(e.certificate);
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }

  async function disconnect() {
    setBusy(true);
    try {
      onDone(await call<Detail>("DELETE", `/${id}/connection`));
      setAddress("");
    } catch (e: any) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <form
      autoComplete="off"
      onSubmit={(e) => {
        e.preventDefault();
        go("");
      }}
      className="max-w-[36rem] space-y-4"
    >
      <div>
        <label htmlFor="sys-address" className="mb-1.5 block text-sm font-medium">Address</label>
        <Input id="sys-address" type="url" inputMode="url" spellCheck={false} value={address} onChange={(e) => { setAddress(e.target.value); setCert(null); }} placeholder="https://10.0.0.5:3371" required />
      </div>
      <div>
        <label htmlFor="sys-token" className="mb-1.5 block text-sm font-medium">Access token</label>
        <Input id="sys-token" type="password" autoComplete="new-password" value={token} onChange={(e) => setToken(e.target.value)} aria-describedby="sys-token-hint" />
        <p id="sys-token-hint" className="mt-1.5 whitespace-pre-line text-sm text-muted-foreground">
          {d.has_token ? "A token is saved. Leave this empty to keep it." : d.hint}
        </p>
      </div>
      {error && <p role="alert" className="break-words text-sm text-destructive">{sentence(error)}.</p>}
      {cert && (
        <div className="space-y-3 rounded-lg border border-input bg-card p-4 text-sm">
          <p>The token was not sent. Accept this certificate only if its fingerprint is the one on the server itself.</p>
          <dl className="space-y-1">
            <div><dt className="inline text-muted-foreground">Name: </dt><dd className="inline break-words">{cert.subject}</dd></div>
            <div><dt className="inline text-muted-foreground">Valid until: </dt><dd className="inline">{when(cert.until)}</dd></div>
            <div><dt className="text-muted-foreground">SHA-256 fingerprint:</dt><dd className="break-all font-mono text-[13px]">{cert.fingerprint.toUpperCase().match(/../g)!.join(":")}</dd></div>
          </dl>
          <Button type="button" variant="outline" disabled={busy} onClick={() => go(cert.fingerprint)}>Accept and connect</Button>
        </div>
      )}
      <div className="flex gap-2">
        <Button type="submit" disabled={busy || !address.trim()}>
          {busy && <Loader2 className="h-4 w-4 animate-spin" />}
          {busy ? "Reading" : connected ? "Save" : "Connect"}
        </Button>
        {connected && <Button type="button" variant="outline" disabled={busy} onClick={disconnect}>Disconnect</Button>}
      </div>
    </form>
  );
}

function Delete({ d, names, onDeleted }: { d: Detail; names: SystemNames; onDeleted: () => void }) {
  const [asked, setAsked] = useState(false);
  const [error, setError] = useState("");
  if (!asked) {
    return (
      <button type="button" onClick={() => setAsked(true)} className="min-h-[44px] text-sm font-medium text-destructive hover:underline">
        Delete this {names.singular}
      </button>
    );
  }
  return (
    <div className="max-w-[36rem] space-y-3 rounded-lg border border-destructive/50 p-4 text-sm">
      <p>This deletes the record of {d.system.name}, its notes and its history here, for everyone. It cannot be undone. The {names.singular} itself is not touched.</p>
      {error && <p role="alert" className="text-destructive">{sentence(error)}</p>}
      <div className="flex gap-2">
        <Button type="button" variant="outline" className="border-destructive text-destructive" onClick={() => call("DELETE", `/${d.system.id}`).then(onDeleted).catch((e) => setError(e.message))}>
          Delete
        </Button>
        <Button type="button" variant="ghost" onClick={() => setAsked(false)}>Keep it</Button>
      </div>
    </div>
  );
}
