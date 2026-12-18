import { useSyncExternalStore } from "react";

const STORAGE_KEY = "pocketcontext.flow.hidden-help";

export interface HelpPrefsState {
  hiddenHelp: string[];
}

let snapshot: HelpPrefsState = { hiddenHelp: readInitial() };
const listeners = new Set<() => void>();

function readInitial(): string[] {
  if (typeof window === "undefined") return [];
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed)
      ? parsed.filter((x): x is string => typeof x === "string")
      : [];
  } catch {
    return [];
  }
}

function persist(next: string[]) {
  snapshot = { hiddenHelp: next };
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
  } catch {
    // ignore storage quota / private-mode errors
  }
  for (const l of listeners) l();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

function getSnapshot(): HelpPrefsState {
  return snapshot;
}

export function useHelpPrefs(): HelpPrefsState {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}

export function isHelpHidden(prefs: HelpPrefsState, id: string): boolean {
  return prefs.hiddenHelp.includes(id);
}

export function setHelpHidden(id: string, hidden: boolean): void {
  const set = new Set(snapshot.hiddenHelp);
  if (hidden) set.add(id);
  else set.delete(id);
  persist(Array.from(set));
}

export function showAllHelp(): void {
  persist([]);
}
