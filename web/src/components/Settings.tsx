import { useEffect, useState } from "react";
import { Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/primitives";
import { api, apiError } from "@/lib/api";

type Current = { title: string; baseUrl: string; model: string; hasKey: boolean };

const trimmed = (url: string) => url.trim().replace(/\/+$/, "");

export function Settings({ onSaved }: { onSaved: () => void }) {
  const [saved, setSaved] = useState<Current | null>(null);
  const [form, setForm] = useState({ title: "", baseUrl: "", model: "", apiKey: "" });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);

  function take(c: Current) {
    setSaved(c);
    setForm({ title: c.title, baseUrl: c.baseUrl, model: c.model, apiKey: "" });
  }

  useEffect(() => {
    api("/api/settings")
      .then(async (r) => {
        if (!r.ok) throw new Error(await apiError(r));
        take(await r.json());
      })
      .catch((e) => setError(e?.message || String(e)));
  }, []);

  function edit(field: keyof typeof form) {
    return (e: React.ChangeEvent<HTMLInputElement>) => {
      setDone(false);
      setForm({ ...form, [field]: e.target.value });
    };
  }

  async function save(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setError("");
    setDone(false);
    try {
      const r = await api("/api/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(form),
      });
      if (!r.ok) throw new Error(await apiError(r));
      take(await r.json());
      setDone(true);
      onSaved();
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setBusy(false);
    }
  }

  if (!saved) {
    return (
      <div className="flex h-full items-center justify-center p-6">
        {error ? <p role="alert" className="text-destructive">{error}</p> : <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />}
      </div>
    );
  }

  const moved = trimmed(form.baseUrl) !== trimmed(saved.baseUrl);
  const changed = moved || form.title.trim() !== saved.title || form.model.trim() !== saved.model || form.apiKey.trim() !== "";
  const keyHint = moved
    ? "Enter the key for the new address. The saved one is not sent there."
    : saved.hasKey
      ? "A key is saved. Leave this empty to keep it."
      : "No key is set, so only search works.";

  return (
    <div className="h-full overflow-y-auto overscroll-contain">
      <form onSubmit={save} autoComplete="off" className="mx-auto max-w-[36rem] space-y-10 px-4 py-6 md:px-6 md:py-8">
        <p className="text-[15px] text-muted-foreground">Changes here apply to everyone who signs in.</p>

        <section className="space-y-5">
          <h2 className="text-lg font-semibold">Name</h2>
          <Field id="set-title" label="Name on the page" hint="Shown at the top of the page and in the browser tab.">
            <Input id="set-title" aria-describedby="set-title-hint" value={form.title} onChange={edit("title")} maxLength={60} required />
          </Field>
        </section>

        <section className="space-y-5">
          <h2 className="text-lg font-semibold">AI service</h2>
          <Field id="set-url" label="Address" hint="Any service with an OpenAI-compatible API. It receives every question asked here.">
            <Input id="set-url" aria-describedby="set-url-hint" type="url" inputMode="url" spellCheck={false} value={form.baseUrl} onChange={edit("baseUrl")} placeholder="https://api.example.com/v1" required />
          </Field>
          <Field id="set-model" label="Model">
            <Input id="set-model" autoCapitalize="none" spellCheck={false} value={form.model} onChange={edit("model")} required />
          </Field>
          <Field id="set-key" label="API key" hint={keyHint}>
            <Input id="set-key" aria-describedby="set-key-hint" type="password" autoComplete="new-password" value={form.apiKey} onChange={edit("apiKey")} required={moved} />
          </Field>
        </section>

        <div className="space-y-3">
          <Button type="submit" disabled={busy || !changed}>
            {busy && <Loader2 className="h-4 w-4 animate-spin" />}
            {busy ? "Checking" : "Save"}
          </Button>
          {error && <p role="alert" className="break-words text-sm text-destructive">{error[0].toUpperCase() + error.slice(1)}</p>}
          {done && <p role="status" className="text-sm text-primary">Saved.</p>}
        </div>
      </form>
    </div>
  );
}

function Field({ id, label, hint, children }: { id: string; label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div>
      <label htmlFor={id} className="mb-1.5 block text-sm font-medium">{label}</label>
      {children}
      {hint && <p id={`${id}-hint`} className="mt-1.5 text-sm text-muted-foreground">{hint}</p>}
    </div>
  );
}
