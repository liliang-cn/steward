import { useState } from "react";
import { Loader2, Search as SearchIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/primitives";
import { api, apiError } from "@/lib/api";

type Hit = { DocumentID: string; Content: string; Score: number };
type Neighbor = { Name: string; Type: string; Via: string; Summary: string; FilePath: string };

export function Search() {
  const [q, setQ] = useState("");
  const [hits, setHits] = useState<Hit[]>([]);
  const [neighbors, setNeighbors] = useState<Neighbor[]>([]);
  const [loading, setLoading] = useState(false);
  const [asked, setAsked] = useState("");
  const [error, setError] = useState("");

  async function run(e: React.FormEvent) {
    e.preventDefault();
    if (!q.trim() || loading) return;
    setLoading(true);
    setError("");
    try {
      const r = await api("/api/search-graph", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ query: q, top_k: 6 }),
      });
      if (!r.ok) throw new Error(await apiError(r));
      const data = await r.json();
      setHits(data.hits || []);
      setNeighbors(data.related_via_graph || []);
      setAsked(q.trim());
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className="flex h-full flex-col">
      <form onSubmit={run} className="mx-auto flex w-full max-w-[56rem] shrink-0 gap-2 px-4 pt-4 md:px-6 md:pt-8">
        <Input type="search" enterKeyHint="search" value={q} onChange={(e) => setQ(e.target.value)} aria-label="Search the documentation" placeholder="Search the documentation" />
        <Button type="submit" disabled={loading || !q.trim()} aria-label="Search">
          {loading ? <Loader2 className="h-4 w-4 animate-spin" /> : <SearchIcon className="h-4 w-4" />}
          <span className="hidden sm:inline">Search</span>
        </Button>
      </form>

      <div key={asked} className="mt-4 min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className="mx-auto max-w-[56rem] space-y-8 px-4 pb-8 md:px-6">
          {error && <p role="alert" className="text-destructive">{error}</p>}
          {!asked && !error && <p className="text-[15px] text-muted-foreground">Finds passages by their words, without AI. Use the exact command, option or message you are looking for.</p>}
          {asked && hits.length === 0 && <p className="text-[15px] text-muted-foreground">Nothing found for “{asked}”. Try fewer or other words.</p>}

          {hits.length > 0 && (
            <ol className="divide-y divide-border">
              {hits.map((h, i) => (
                <li key={i} className="py-4 first:pt-0">
                  <Passage hit={h} />
                </li>
              ))}
            </ol>
          )}

          {neighbors.length > 0 && (
            <section>
              <h2 className="mb-1 text-lg font-semibold">Related</h2>
              <ul className="divide-y divide-border">
                {neighbors.map((n, i) => (
                  <li key={i} className="py-3">
                    <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
                      <span className="break-all font-medium">{n.Name}</span>
                      <span className="break-all text-[13px] text-muted-foreground">{[n.Type, n.Via, n.FilePath].filter(Boolean).join(", ")}</span>
                    </div>
                    {n.Summary && <p className="mt-0.5 line-clamp-2 break-words text-sm text-muted-foreground">{n.Summary}</p>}
                  </li>
                ))}
              </ul>
            </section>
          )}
        </div>
      </div>
    </div>
  );
}

// Passage is one hit, cut short until it is opened.
function Passage({ hit }: { hit: Hit }) {
  const long = hit.Content.length > 320 || hit.Content.split("\n").length > 5;
  const [open, setOpen] = useState(false);
  return (
    <>
      <h3 className="mb-1 break-all text-[15px] font-medium text-primary">{hit.DocumentID}</h3>
      <p className={`whitespace-pre-line break-words text-[15px] leading-relaxed ${long && !open ? "line-clamp-5" : ""}`}>{hit.Content}</p>
      {long && (
        <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} className="min-h-[36px] text-sm font-medium text-primary hover:underline">
          {open ? "Show less" : "Show all"}
        </button>
      )}
    </>
  );
}
