import { useState } from "react";
import { FileUp, Loader2 } from "lucide-react";
import { Badge } from "@/components/ui/primitives";
import { Markdown } from "@/components/Markdown";
import { api, apiError } from "@/lib/api";
import { cn } from "@/lib/utils";

type Finding = { Severity: string; Count: number; Files: string[]; Sample: { Message: string; File: string; Line: number; Context: string[] | null } };
type Report = { files_scanned: number; files_total: number; findings: number; groups: Finding[] | null; diagnosis?: string; diagnosis_error?: string };

const SHOWN = 15;

export function LogAnalysis() {
  const [busy, setBusy] = useState(false);
  const [rep, setRep] = useState<Report | null>(null);
  const [error, setError] = useState("");
  const [name, setName] = useState("");
  const [drag, setDrag] = useState(false);
  const [all, setAll] = useState(false);

  async function upload(file: File) {
    if (busy) return;
    setBusy(true);
    setRep(null);
    setError("");
    setAll(false);
    setName(file.name);
    try {
      const fd = new FormData();
      fd.append("log", file);
      const r = await api("/api/analyze-log?diagnose=true", { method: "POST", body: fd });
      if (!r.ok) throw new Error(await apiError(r));
      setRep(await r.json());
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setBusy(false);
    }
  }

  const groups = rep?.groups || [];

  return (
    <div className="h-full overflow-y-auto overscroll-contain">
      <div className="mx-auto max-w-[56rem] space-y-6 px-4 py-6 md:px-6 md:py-8">
        <label
          onDragOver={(e) => {
            e.preventDefault();
            setDrag(true);
          }}
          onDragLeave={() => setDrag(false)}
          onDrop={(e) => {
            e.preventDefault();
            setDrag(false);
            if (e.dataTransfer.files[0]) upload(e.dataTransfer.files[0]);
          }}
          className={cn(
            "flex cursor-pointer items-center gap-4 rounded-lg border border-dashed border-input bg-card px-4 transition-colors focus-within:border-ring focus-within:ring-1 focus-within:ring-ring hover:border-primary md:px-6",
            rep || busy ? "py-4" : "py-8 md:py-14",
            drag && "border-primary bg-secondary"
          )}
        >
          {busy ? <Loader2 className="h-6 w-6 shrink-0 animate-spin text-primary" /> : <FileUp className="h-6 w-6 shrink-0 text-primary" />}
          <span className="min-w-0">
            <span className="block break-words font-medium">{busy ? `Reading ${name}` : rep || error ? "Choose another log" : "Choose a log or a support bundle"}</span>
            <span className="mt-0.5 block text-sm text-muted-foreground">
              {busy ? "Finding the problems, then asking the AI for the cause" : "A log file, .tar.gz, .tar.xz, .zip or .gz"}
            </span>
          </span>
          <input
            type="file"
            className="sr-only"
            disabled={busy}
            onChange={(e) => {
              const f = e.target.files?.[0];
              e.target.value = ""; // so that the same file can be chosen again
              if (f) upload(f);
            }}
          />
        </label>

        {error && (
          <p role="alert" className="break-words text-destructive">
            Could not analyze {name}: {error}
          </p>
        )}

        {rep && (
          <>
            <p className="text-[15px] text-muted-foreground">
              <span className="break-all font-medium text-foreground">{name}</span>: {groups.length.toLocaleString()} distinct {groups.length === 1 ? "problem" : "problems"} from{" "}
              {rep.findings.toLocaleString()} log lines, in {rep.files_scanned.toLocaleString()} of {rep.files_total.toLocaleString()} files.
            </p>

            {rep.diagnosis && (
              <section>
                <h2 className="mb-3 text-lg font-semibold">Diagnosis</h2>
                <Markdown>{rep.diagnosis}</Markdown>
              </section>
            )}
            {rep.diagnosis_error && <p className="text-sm text-destructive">No AI diagnosis: {rep.diagnosis_error}</p>}

            {groups.length > 0 && (
              <section>
                <h2 className="mb-1 text-lg font-semibold">Problems found</h2>
                <ol className="divide-y divide-border">
                  {groups.slice(0, all ? 200 : SHOWN).map((g, i) => (
                    <li key={i} className="py-3.5">
                      <p className="break-words font-mono text-[13px] leading-relaxed">{g.Sample.Message}</p>
                      <div className="mt-1.5 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[13px] text-muted-foreground">
                        <Badge variant={g.Severity === "WARN" ? "warn" : "danger"}>{g.Severity}</Badge>
                        <span>
                          {g.Count.toLocaleString()} {g.Count === 1 ? "time" : "times"}
                        </span>
                        <span className="min-w-0 break-all">
                          {g.Sample.File}:{g.Sample.Line}
                          {g.Files.length > 1 && ` and ${g.Files.length - 1} more`}
                        </span>
                      </div>
                      {g.Sample.Context && g.Sample.Context.length > 0 && (
                        <pre className="mt-2 max-h-40 overflow-auto rounded-md bg-secondary/60 p-3 font-mono text-xs leading-relaxed text-muted-foreground">
                          {g.Sample.Context.join("\n")}
                        </pre>
                      )}
                    </li>
                  ))}
                </ol>
                {!all && groups.length > SHOWN && (
                  <button type="button" onClick={() => setAll(true)} className="mt-2 min-h-[44px] text-sm font-medium text-primary hover:underline">
                    Show {groups.length > 200 ? "the first 200" : `all ${groups.length}`}
                  </button>
                )}
              </section>
            )}
          </>
        )}
      </div>
    </div>
  );
}
