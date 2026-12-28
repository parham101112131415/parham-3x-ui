// Last-used create defaults (item 10): the operator usually sells the same
// package repeatedly, so totalGB (in GB, as typed) and duration survive in
// localStorage and prefill the next create form.
const STORAGE_KEY = 'clientsLastCreateDefaults';
export const GB_BYTES = 1024 * 1024 * 1024;

export interface LastCreateDefaults {
  totalGB: number;
  durationDays: number;
}

export function readLastCreateDefaults(): LastCreateDefaults {
  try {
    const raw = JSON.parse(localStorage.getItem(STORAGE_KEY) || '{}') as Partial<
      Record<keyof LastCreateDefaults, unknown>
    >;
    return {
      totalGB: typeof raw.totalGB === 'number' && raw.totalGB > 0 ? raw.totalGB : 0,
      durationDays:
        typeof raw.durationDays === 'number' && raw.durationDays > 0
          ? Math.trunc(raw.durationDays)
          : 0,
    };
  } catch {
    return { totalGB: 0, durationDays: 0 };
  }
}

export function saveLastCreateDefaults(defaults: LastCreateDefaults): void {
  try {
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({
        totalGB: defaults.totalGB > 0 ? defaults.totalGB : 0,
        durationDays: defaults.durationDays > 0 ? Math.trunc(defaults.durationDays) : 0,
      }),
    );
  } catch {
    // Storage may be unavailable (private mode); defaults are best-effort.
  }
}

// Expiry for a duration in days lands at 23:59:59.999 local time on the
// target day, so a "30 days" client keeps the whole last day.
export function expiryEndOfDayAfter(days: number, now = Date.now()): number {
  if (!days || days <= 0) return 0;
  const d = new Date(now);
  d.setDate(d.getDate() + Math.trunc(days));
  d.setHours(23, 59, 59, 999);
  return d.getTime();
}

// Inverse of expiryEndOfDayAfter, for remembering a manually picked date.
export function durationDaysUntil(expiryTime: number, now = Date.now()): number {
  if (!expiryTime || expiryTime <= now) return 0;
  const endToday = new Date(now);
  endToday.setHours(23, 59, 59, 999);
  const endExpiry = new Date(expiryTime);
  endExpiry.setHours(23, 59, 59, 999);
  return Math.max(0, Math.round((endExpiry.getTime() - endToday.getTime()) / 86400000));
}

export function planLabelParts(plan: { totalGB: number; durationDays: number }): string {
  const gb = plan.totalGB > 0 ? `${trimNumber(plan.totalGB / GB_BYTES)} GB` : '∞ GB';
  const days = plan.durationDays > 0 ? `${plan.durationDays}d` : '∞d';
  return `${gb} / ${days}`;
}

function trimNumber(n: number): string {
  return String(Math.round(n * 100) / 100);
}

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}
