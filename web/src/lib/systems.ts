import { api, apiError } from "@/lib/api";

export type SystemNames = { label: string; singular: string };

export type Summary = {
  id: string;
  name: string;
  connected: boolean;
  problems: number;
  errors: number;
  error?: string;
  checked?: string;
  known: boolean;
  places: number;
  items: number;
};

type Fact = { name: string; value: string };
export type Copy = { place: string; state: string; ok: boolean; active?: boolean };
export type Snapshot = {
  taken: string;
  facts?: Fact[];
  places?: { name: string; state: string; ok: boolean; facts?: Fact[] }[];
  items?: { name: string; facts?: Fact[]; on?: Copy[] }[];
  tables?: { title: string; columns: string[]; rows: string[][] }[];
  problems?: { error: boolean; text: string }[];
};
export type Event = { at: string; by?: string; what?: string; check?: boolean; error?: string; tries?: number; problems?: number; changes?: string[] };
export type Note = { id: string; text: string; by?: string; at: string; chat?: boolean };
export type Detail = {
  summary: Summary;
  system: { id: string; name: string; address?: string; fingerprint?: string; notes?: Note[]; snapshot?: Snapshot; events?: Event[] };
  has_token: boolean;
  may_connect: boolean;
  may_delete: boolean;
  hint?: string;
};

export type Certificate = { fingerprint: string; subject: string; until: string };

// CertificateError asks for a person's decision about a certificate.
export class CertificateError extends Error {
  constructor(message: string, readonly certificate: Certificate) {
    super(message);
  }
}

export async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const init: RequestInit = method === "GET" ? {} : { method, headers: { "Content-Type": "application/json" }, body: JSON.stringify(body ?? {}) };
  const r = await api("/api/systems" + path, init);
  if (r.status === 409) {
    const b = await r.json().catch(() => null);
    if (b?.certificate) throw new CertificateError(b.error, b.certificate);
    throw new Error(b?.error || "the server refused");
  }
  if (!r.ok) throw new Error(await apiError(r));
  return r.json();
}

export const when = (t: string) => new Date(t).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

export const sentence = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s);
