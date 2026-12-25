import { useState } from "react";
import { ChevronRight } from "lucide-react";
import { Badge } from "@/components/ui/primitives";

type Group = { Severity: string; Count: number; Files: string[]; Sample: { Message: string; File: string; Line: number; Context: string[] | null } };
export type Report = { name: string; files_scanned: number; files_total: number; findings: number; problems: number; groups: Group[] | null };

const SHOWN = 10;

// LogReport is what was found in an attached log: one line, which opens into the
// problems with their real names.
export function LogReport({ r }: { r: Report }) {
  const [all, setAll] = useState(false);
  const groups = r.groups || [];
  return (
    <details className="group mb-3 text-sm">
      <summary className="flex min-h-[32px] cursor-pointer list-none items-start gap-1.5 text-muted-foreground [&::-webkit-details-marker]:hidden">
        <ChevronRight className="mt-0.5 h-4 w-4 shrink-0 transition-transform group-open:rotate-90" />
        <span className="min-w-0 break-words">
          {r.name}: {r.problems.toLocaleString()} {r.problems === 1 ? "problem" : "problems"} in {r.findings.toLocaleString()} log lines
          {r.files_total > 1 && `, ${r.files_scanned.toLocaleString()} of ${r.files_total.toLocaleString()} files read`}
        </span>
      </summary>
      <ol className="ml-[7px] mt-1 divide-y divide-border border-l border-border pl-4">
        {groups.slice(0, all ? groups.length : SHOWN).map((g, i) => (
          <li key={i} className="py-2.5">
            <p className="break-words font-mono text-[13px] leading-relaxed">{g.Sample.Message}</p>
            <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[13px] text-muted-foreground">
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
              <pre className="mt-2 max-h-40 overflow-auto rounded-md bg-secondary/60 p-3 font-mono text-xs leading-relaxed text-muted-foreground">{g.Sample.Context.join("\n")}</pre>
            )}
          </li>
        ))}
      </ol>
      {groups.length === 0 && <p className="ml-6 mt-1 text-muted-foreground">No known kind of problem was found. That does not mean that there is none.</p>}
      {!all && groups.length > SHOWN && (
        <button type="button" onClick={() => setAll(true)} className="ml-6 min-h-[36px] font-medium text-primary hover:underline">
          Show {groups.length < r.problems ? `the first ${groups.length}` : `all ${groups.length}`}
        </button>
      )}
    </details>
  );
}
