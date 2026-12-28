// Shared bits for the Tools page tabs (diagnostics / security / ops).
// The JSON-body endpoints need an explicit header: HttpUtil posts form data
// by default and these handlers bind JSON.
export const JSON_HEADERS = { headers: { 'Content-Type': 'application/json' } };

export function fmtUnix(sec?: number): string {
  if (!sec) return '—';
  return new Date(sec * 1000).toLocaleString();
}
