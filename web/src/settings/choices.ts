export type Choice = { label: string; value: number };

export const pollChoices: Choice[] = [
  { label: "1 minute", value: 1 },
  { label: "2 minutes", value: 2 },
  { label: "5 minutes", value: 5 },
  { label: "10 minutes", value: 10 },
  { label: "15 minutes", value: 15 },
];

export const remindChoices: Choice[] = [
  { label: "Never", value: 0 },
  { label: "15 minutes", value: 15 },
  { label: "30 minutes", value: 30 },
  { label: "1 hour", value: 60 },
  { label: "2 hours", value: 120 },
  { label: "4 hours", value: 240 },
  { label: "Day", value: 1440 },
];

export const staleChoices: Choice[] = [
  { label: "1 week", value: 7 },
  { label: "2 weeks", value: 14 },
  { label: "30 days", value: 30 },
  { label: "60 days", value: 60 },
  { label: "90 days", value: 90 },
  { label: "Never", value: 0 },
];

// Monday first, as on a work calendar. Values are the JavaScript and Go weekday.
export const days: Choice[] = [
  { label: "Monday", value: 1 },
  { label: "Tuesday", value: 2 },
  { label: "Wednesday", value: 3 },
  { label: "Thursday", value: 4 },
  { label: "Friday", value: 5 },
  { label: "Saturday", value: 6 },
  { label: "Sunday", value: 0 },
];

// withValue adds value to choices when no choice has it, so a hand edit of
// config.json still shows in the select.
export function withValue(choices: Choice[], value: number, unit: string): Choice[] {
  if (choices.some((c) => c.value === value)) return choices;
  return [...choices, { label: `${value} ${unit}`, value }].sort((a, b) => a.value - b.value);
}

export function hourLabel(h: number): string {
  if (h === 0 || h === 24) return "Midnight";
  if (h === 12) return "Noon";
  return h < 12 ? `${h} AM` : `${h - 12} PM`;
}

export const startHours = (end: number): Choice[] =>
  Array.from({ length: end }, (_, h) => ({ label: hourLabel(h), value: h }));

export const endHours = (start: number): Choice[] =>
  Array.from({ length: 24 - start }, (_, i) => ({ label: hourLabel(start + 1 + i), value: start + 1 + i }));

// daySummary names a set of days in a few words: "Weekdays", "Mon, Wed".
export function daySummary(set: number[]): string {
  const has = (...ds: number[]) => ds.every((d) => set.includes(d));
  if (set.length === 0) return "No days";
  if (set.length === 7) return "Every day";
  if (set.length === 5 && has(1, 2, 3, 4, 5)) return "Weekdays";
  if (set.length === 2 && has(0, 6)) return "Weekends";
  return days
    .filter((d) => set.includes(d.value))
    .map((d) => d.label.slice(0, 3))
    .join(", ");
}

// toggle adds x to list, or removes it when the list has it.
export function toggle<T>(list: T[], x: T, same: (a: T, b: T) => boolean = (a, b) => a === b): T[] {
  return list.some((y) => same(x, y)) ? list.filter((y) => !same(x, y)) : [...list, x];
}

export const sameOrg = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();
