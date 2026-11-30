// Kleine hooks om gegevens te laden en wijzigingen te versturen, met Nederlandse foutmeldingen.
import { useCallback, useEffect, useRef, useState, type DependencyList } from "react";
import { errorMessage, fieldErrors } from "./client";

interface FetchResult<T> {
  data?: T;
  error?: unknown;
  response?: Response;
}

/** Fout van de API met eventuele meldingen per veld. */
export class ApiCallError extends Error {
  constructor(
    message: string,
    readonly fields: Record<string, string> = {},
    readonly status?: number,
  ) {
    super(message);
    this.name = "ApiCallError";
  }
}

/** Geeft data terug of gooit een ApiCallError. Netwerkfouten worden ook een nette melding. */
export async function unwrap<T>(promise: Promise<FetchResult<T>>): Promise<T> {
  let result: FetchResult<T>;
  try {
    result = await promise;
  } catch (err) {
    throw new ApiCallError(errorMessage(err));
  }
  if (result.error !== undefined) {
    throw new ApiCallError(errorMessage(result.error), fieldErrors(result.error), result.response?.status);
  }
  return result.data as T;
}

export interface LoadState<T> {
  data: T | undefined;
  error: string | null;
  loading: boolean;
  reload: () => Promise<void>;
  setData: (update: T | ((current: T | undefined) => T | undefined)) => void;
}

/** Laadt gegevens bij het tonen en als `deps` veranderen. */
export function useLoad<T>(load: () => Promise<FetchResult<T>>, deps: DependencyList): LoadState<T> {
  const [data, setData] = useState<T | undefined>(undefined);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const loadRef = useRef(load);
  loadRef.current = load;
  const generation = useRef(0);

  const reload = useCallback(async () => {
    const mine = ++generation.current;
    setLoading(true);
    try {
      const value = await unwrap(loadRef.current());
      if (mine !== generation.current) return;
      setData(value);
      setError(null);
    } catch (err) {
      if (mine !== generation.current) return;
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      if (mine === generation.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void reload();
    return () => {
      generation.current++;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);

  return { data, error, loading, reload, setData };
}

export interface ActionState {
  busy: boolean;
  error: string | null;
  fields: Record<string, string>;
  message: string | null;
  run: <T>(fn: () => Promise<T>, success?: string) => Promise<T | undefined>;
  clear: () => void;
}

/** Voor knoppen en formulieren: bezig-status, foutmelding, veldmeldingen en een bevestiging. */
export function useAction(): ActionState {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [fields, setFields] = useState<Record<string, string>>({});
  const [message, setMessage] = useState<string | null>(null);

  const run = useCallback(async <T,>(fn: () => Promise<T>, success?: string) => {
    setBusy(true);
    setError(null);
    setFields({});
    setMessage(null);
    try {
      const value = await fn();
      if (success) setMessage(success);
      return value;
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      if (err instanceof ApiCallError) setFields(err.fields);
      return undefined;
    } finally {
      setBusy(false);
    }
  }, []);

  const clear = useCallback(() => {
    setError(null);
    setFields({});
    setMessage(null);
  }, []);

  return { busy, error, fields, message, run, clear };
}
