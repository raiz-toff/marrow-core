export interface MarrowReadyMessage { type: "marrow:ready"; nonce: string; }
export interface MarrowInitMessage { type: "marrow:init"; protocol: "1.0"; nonce: string; context?: Record<string, unknown>; }
export interface MarrowHostPort { postMessage(message: unknown): void; onmessage: ((event: MessageEvent<unknown>) => void) | null; }
