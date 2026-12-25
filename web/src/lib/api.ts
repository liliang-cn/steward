// api is fetch for the steward API. A 401 means the sign-in ended: loading the page
// again brings up whatever login stands in front of it.
export async function api(input: string, init?: RequestInit): Promise<Response> {
  const res = await fetch(input, init);
  if (res.status === 401) window.location.reload();
  return res;
}

// apiError is the server's own message for a failed request.
export async function apiError(res: Response): Promise<string> {
  const body = await res.json().catch(() => null);
  return body?.error || `the server answered ${res.status}`;
}
