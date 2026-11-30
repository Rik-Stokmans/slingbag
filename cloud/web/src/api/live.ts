// Live-updates voor medewerkers: status van apparaten en resultaten van opdrachten
// (docs/protocol.md 7.3, `GET /v1/live/ws`). De app praat met een LiveSource; in de demomodus en in
// tests is dat een nagebootste bron.
import type { Schemas } from "./client";

export type LiveMessage =
  | { t: "device_status"; device_id: string; online: boolean; status: Schemas["DeviceStatus"] | null }
  | { t: "command_result"; device_id: string; cmd_id: string; result: Schemas["CommandAck"]["result"]; message?: string };

export type LiveListener = (message: LiveMessage) => void;

export interface LiveSource {
  subscribe(listener: LiveListener): () => void;
  /** "verbonden", "verbinden" of "uit", om in de app te tonen. */
  readonly state: LiveState;
  onState(listener: (state: LiveState) => void): () => void;
}

export type LiveState = "verbonden" | "verbinden" | "uit";

/** Eenvoudige bron die berichten doorgeeft die iemand anders aanlevert (demomodus en tests). */
export class LocalLiveSource implements LiveSource {
  private readonly listeners = new Set<LiveListener>();
  private readonly stateListeners = new Set<(state: LiveState) => void>();
  state: LiveState = "verbonden";

  subscribe(listener: LiveListener): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  onState(listener: (state: LiveState) => void): () => void {
    this.stateListeners.add(listener);
    return () => this.stateListeners.delete(listener);
  }

  emit(message: LiveMessage) {
    for (const listener of [...this.listeners]) listener(message);
  }
}

export interface WebSocketLiveOptions {
  getToken: () => string | null;
  baseUrl?: string;
  WebSocketImpl?: typeof WebSocket;
  random?: () => number;
}

/** Echte verbinding met de API. Opent pas een socket als iemand luistert en verbindt opnieuw met wachttijd. */
export class WebSocketLiveSource implements LiveSource {
  private readonly listeners = new Set<LiveListener>();
  private readonly stateListeners = new Set<(state: LiveState) => void>();
  private socket: WebSocket | null = null;
  private retry = 0;
  private timer: ReturnType<typeof setTimeout> | null = null;
  state: LiveState = "uit";

  constructor(private readonly options: WebSocketLiveOptions) {}

  subscribe(listener: LiveListener): () => void {
    this.listeners.add(listener);
    if (!this.socket && !this.timer) this.connect();
    return () => {
      this.listeners.delete(listener);
      if (this.listeners.size === 0) this.shutdown();
    };
  }

  onState(listener: (state: LiveState) => void): () => void {
    this.stateListeners.add(listener);
    return () => this.stateListeners.delete(listener);
  }

  private setState(state: LiveState) {
    this.state = state;
    for (const listener of this.stateListeners) listener(state);
  }

  url(): string {
    const base = this.options.baseUrl || (typeof location !== "undefined" ? location.origin : "http://localhost");
    const url = new URL("/v1/live/ws", base);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    return url.toString();
  }

  private connect() {
    const token = this.options.getToken();
    if (!token) {
      this.setState("uit");
      return;
    }
    const Impl = this.options.WebSocketImpl ?? WebSocket;
    this.setState("verbinden");
    // Een browser kan geen Authorization-header meesturen: het token gaat als tweede subprotocol mee.
    const socket = new Impl(this.url(), ["slingbag.v1", `bearer.${token}`]);
    this.socket = socket;
    socket.onopen = () => {
      this.retry = 0;
      this.setState("verbonden");
    };
    socket.onmessage = (event) => {
      try {
        const message = JSON.parse(String(event.data)) as LiveMessage;
        if (message.t === "device_status" || message.t === "command_result") {
          for (const listener of [...this.listeners]) listener(message);
        }
      } catch {
        // onbekend bericht: negeren
      }
    };
    socket.onclose = () => {
      this.socket = null;
      if (this.listeners.size === 0) {
        this.setState("uit");
        return;
      }
      this.setState("verbinden");
      // 1 s, 2 s, 4 s … maximaal 60 s, met willekeur (7.3).
      const delay = Math.min(60_000, 1000 * 2 ** this.retry) * (0.5 + (this.options.random ?? Math.random)() / 2);
      this.retry++;
      this.timer = setTimeout(() => {
        this.timer = null;
        this.connect();
      }, delay);
    };
  }

  private shutdown() {
    if (this.timer) clearTimeout(this.timer);
    this.timer = null;
    const socket = this.socket;
    this.socket = null;
    socket?.close();
    this.setState("uit");
  }
}
