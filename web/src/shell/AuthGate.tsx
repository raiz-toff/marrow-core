import { useEffect, useState, type FormEvent } from "react";
import { Button, Input, Surface } from "@marrow/ui-primitives";
import {
  beginPasskeyAuth,
  finishPasskeyAuth,
  getAuthMethods,
  loginWithAdapter,
  setBearerToken,
} from "../api/client";
import { MarrowApiError } from "../api/errors";
import type { AuthMethodsResponse } from "../api/types";
import { StatusBanner } from "./StatusBanner";

export interface AuthGateProps {
  reasonCode?: string;
  reasonMessage?: string;
  onAuthenticated: () => void;
  onStartOidcLogin?: () => void;
}

const SAFE_AUTH_ERROR_RE = /^[A-Z0-9_]{1,64}$/;

function readAndScrubAuthErrorFromSearch(): string | null {
  if (typeof window === "undefined") {
    return null;
  }
  const params = new URLSearchParams(window.location.search);
  const raw = params.get("auth_error");
  if (raw === null) {
    return null;
  }
  params.delete("auth_error");
  const qs = params.toString();
  const nextUrl = `${window.location.pathname}${qs.length > 0 ? `?${qs}` : ""}${window.location.hash}`;
  window.history.replaceState(null, "", nextUrl);

  const sanitized = raw.trim().toUpperCase().replace(/[^A-Z0-9_]/g, "");
  return SAFE_AUTH_ERROR_RE.test(sanitized) ? sanitized : "UNAUTHENTICATED";
}

function readLoginTicketFromHash(): string | null {
  if (typeof window === "undefined") {
    return null;
  }
  const rawHash = window.location.hash;
  if (!rawHash || rawHash.length < 2) {
    return null;
  }
  const trimmed = rawHash.startsWith("#") ? rawHash.slice(1) : rawHash;
  const params = new URLSearchParams(trimmed);
  const ticket = params.get("login");
  if (ticket === null || ticket.trim().length === 0) {
    return null;
  }
  return ticket.trim();
}

function clearUrlFragment(): void {
  if (typeof window === "undefined") {
    return;
  }
  const cleanUrl = `${window.location.pathname}${window.location.search}`;
  window.history.replaceState(null, "", cleanUrl);
}

function base64UrlToBytes(input: string): Uint8Array<ArrayBuffer> {
  const padded = input.replace(/-/g, "+").replace(/_/g, "/");
  const padLen = (4 - (padded.length % 4)) % 4;
  const binary = atob(`${padded}${"=".repeat(padLen)}`);
  const buffer = new ArrayBuffer(binary.length);
  const bytes = new Uint8Array(buffer);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

function bytesToBase64Url(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  let binary = "";
  for (let i = 0; i < bytes.length; i += 1) {
    binary += String.fromCharCode(bytes[i]!);
  }
  return btoa(binary)
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

function isWebAuthnAvailable(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.PublicKeyCredential === "function" &&
    typeof window.navigator?.credentials?.get === "function"
  );
}

export function AuthGate({
  reasonCode,
  reasonMessage,
  onAuthenticated,
  onStartOidcLogin,
}: AuthGateProps) {
  const [methods, setMethods] = useState<AuthMethodsResponse | null>(null);
  const [methodsLoaded, setMethodsLoaded] = useState<boolean>(false);
  const [pendingAction, setPendingAction] = useState<boolean>(false);
  const [authError, setAuthError] = useState<{
    code: string;
    message: string;
  } | null>(null);

  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [passkeyPrincipal, setPasskeyPrincipal] = useState("");
  const [ticketDraft, setTicketDraft] = useState("");
  const [tokenDraft, setTokenDraft] = useState("");
  const [tokenError, setTokenError] = useState<string | undefined>(undefined);

  useEffect(() => {
    let cancelled = false;
    const ac = new AbortController();

    async function initAuthGate(): Promise<void> {
      const searchErrorCode = readAndScrubAuthErrorFromSearch();
      if (searchErrorCode !== null) {
        setAuthError({
          code: searchErrorCode,
          message: `${searchErrorCode}: Single sign-on failed. Retry or use another sign-in method.`,
        });
      }

      const hashTicket = readLoginTicketFromHash();
      if (hashTicket !== null) {
        clearUrlFragment();
        setPendingAction(true);
        try {
          await loginWithAdapter({ adapter: "cli-login", ticket: hashTicket });
          if (!cancelled) {
            onAuthenticated();
          }
          return;
        } catch (err) {
          if (!cancelled) {
            if (err instanceof MarrowApiError) {
              setAuthError({ code: err.code, message: err.userMessage });
            } else {
              setAuthError({
                code: "UNAUTHENTICATED",
                message:
                  "UNAUTHENTICATED: The login ticket failed. Run marrow auth login again.",
              });
            }
          }
        } finally {
          if (!cancelled) {
            setPendingAction(false);
          }
        }
      }

      try {
        const res = await getAuthMethods({ signal: ac.signal });
        if (!cancelled) {
          setMethods(res);
          setMethodsLoaded(true);
        }
      } catch {
        if (!cancelled) {
          setMethods(null);
          setMethodsLoaded(true);
        }
      }
    }

    void initAuthGate();
    return () => {
      cancelled = true;
      ac.abort();
    };
  }, [onAuthenticated]);

  const localMode = methods?.mode === "local";
  const adapters = new Set(localMode ? methods.adapters : []);
  const cliLoginEnabled = adapters.has("cli-login");
  const oidcEnabled = adapters.has("oidc");
  const passkeyEnabled = adapters.has("passkey");
  const userpassEnabled =
    adapters.has("userpass") && methods?.policy_profile !== "enterprise";
  const showFallbackBearer = !localMode;
  const webAuthnReady = isWebAuthnAvailable();

  function recordAuthFailure(err: unknown, fallbackMessage: string): void {
    if (err instanceof MarrowApiError) {
      setAuthError({ code: err.code, message: err.userMessage });
      return;
    }
    setAuthError({ code: "UNAUTHENTICATED", message: fallbackMessage });
  }

  async function handleTicketSubmit(
    event: FormEvent<HTMLFormElement>,
  ): Promise<void> {
    event.preventDefault();
    const ticket = ticketDraft.trim();
    if (ticket.length === 0) {
      setAuthError({
        code: "UNAUTHENTICATED",
        message: "UNAUTHENTICATED: Enter a single-use CLI login ticket.",
      });
      return;
    }
    setPendingAction(true);
    setAuthError(null);
    try {
      await loginWithAdapter({ adapter: "cli-login", ticket });
      setTicketDraft("");
      onAuthenticated();
    } catch (err) {
      recordAuthFailure(
        err,
        "UNAUTHENTICATED: The login ticket failed. Run marrow auth login again.",
      );
    } finally {
      setPendingAction(false);
    }
  }

  async function handlePasskeySignIn(): Promise<void> {
    if (!webAuthnReady) {
      setAuthError({
        code: "WEBAUTHN_UNAVAILABLE",
        message:
          "WEBAUTHN_UNAVAILABLE: Passkeys require HTTPS or localhost with browser WebAuthn support.",
      });
      return;
    }
    setPendingAction(true);
    setAuthError(null);
    try {
      const challenge = await beginPasskeyAuth(passkeyPrincipal);
      const allowCredentials: PublicKeyCredentialDescriptor[] | undefined =
        challenge.allow_credentials?.map((id) => ({
          type: "public-key",
          id: base64UrlToBytes(id),
        }));
      const credential = await window.navigator.credentials.get({
        publicKey: {
          challenge: base64UrlToBytes(challenge.challenge),
          rpId: challenge.rp_id || undefined,
          timeout: challenge.timeout_ms,
          allowCredentials,
        },
      });
      if (
        credential === null ||
        !(credential instanceof PublicKeyCredential)
      ) {
        setAuthError({
          code: "UNAUTHENTICATED",
          message: "UNAUTHENTICATED: Passkey assertion was cancelled.",
        });
        return;
      }
      const assertion = credential.response as AuthenticatorAssertionResponse;
      await finishPasskeyAuth({
        challenge_id: challenge.challenge_id,
        credential_id: bytesToBase64Url(credential.rawId),
        authenticator_data: bytesToBase64Url(assertion.authenticatorData),
        client_data_json: bytesToBase64Url(assertion.clientDataJSON),
        signature: bytesToBase64Url(assertion.signature),
      });
      onAuthenticated();
    } catch (err) {
      recordAuthFailure(
        err,
        "UNAUTHENTICATED: Passkey verification failed. Retry or use another method.",
      );
    } finally {
      setPendingAction(false);
    }
  }

  async function handleUserPassSubmit(
    event: FormEvent<HTMLFormElement>,
  ): Promise<void> {
    event.preventDefault();
    setPendingAction(true);
    setAuthError(null);
    try {
      await loginWithAdapter({
        adapter: "userpass",
        username: username.trim(),
        password,
      });
      setPassword("");
      onAuthenticated();
    } catch (err) {
      recordAuthFailure(
        err,
        "UNAUTHENTICATED: Username or password check failed. Retry sign-in.",
      );
    } finally {
      setPendingAction(false);
    }
  }

  function handleBearerSubmit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    try {
      setBearerToken(tokenDraft);
      setTokenDraft("");
      setTokenError(undefined);
      setAuthError(null);
      onAuthenticated();
    } catch (err) {
      if (err instanceof MarrowApiError) {
        setTokenError(err.userMessage);
      } else {
        setTokenError(
          "UNAUTHENTICATED: Enter a non-empty PASETO v4.public Bearer token.",
        );
      }
    }
  }

  const activeBanner =
    authError !== null
      ? authError
      : reasonMessage !== undefined && reasonMessage.length > 0
        ? { code: reasonCode ?? "UNAUTHENTICATED", message: reasonMessage }
        : null;

  return (
    <div className="marrow-auth-backdrop">
      <Surface
        as="section"
        border="all"
        padded={false}
        className="marrow-auth-card"
        aria-label="Session Authentication"
      >
        <div className="marrow-auth-header">
          <h1 className="marrow-auth-title">Marrow Core Host Shell</h1>
          {methods !== null && (
            <span className="marrow-brand-tag">
              {methods.policy_profile}
            </span>
          )}
        </div>
        <p className="marrow-auth-copy">
          {localMode
            ? "Sign in with an enabled adapter to start an HttpOnly session."
            : "Enter a PASETO v4.public Bearer token to start an in-memory session."}
        </p>

        {activeBanner !== null && (
          <StatusBanner
            tone="error"
            code={activeBanner.code}
            message={activeBanner.message}
          />
        )}

        {!methodsLoaded && (
          <p className="marrow-auth-copy">Checking authentication methods...</p>
        )}

        {oidcEnabled && (
          <div className="marrow-auth-section">
            <p className="marrow-auth-copy">
              Use your organization identity provider to start a session.
            </p>
            <div className="marrow-auth-actions">
              <Button
                type="button"
                variant="primary"
                disabled={pendingAction}
                onClick={() => {
                  if (onStartOidcLogin) {
                    onStartOidcLogin();
                  } else if (typeof window !== "undefined") {
                    window.location.assign("/v1/auth/oidc/login");
                  }
                }}
              >
                Sign in with SSO (OIDC)
              </Button>
            </div>
          </div>
        )}

        {passkeyEnabled && (
          <div className="marrow-auth-section">
            <Input
              type="text"
              label="Principal ID (Optional)"
              hint="Leave empty for discoverable passkeys."
              mono
              autoComplete="username webauthn"
              value={passkeyPrincipal}
              onChange={(event) => setPasskeyPrincipal(event.target.value)}
            />
            {!webAuthnReady && (
              <p className="marrow-auth-notice">
                Passkeys require HTTPS or localhost with browser WebAuthn
                support.
              </p>
            )}
            <div className="marrow-auth-actions">
              <Button
                type="button"
                variant="primary"
                disabled={pendingAction || !webAuthnReady}
                onClick={() => {
                  void handlePasskeySignIn();
                }}
              >
                Sign in with Passkey
              </Button>
            </div>
          </div>
        )}

        {userpassEnabled && (
          <form
            className="marrow-auth-form marrow-auth-section"
            onSubmit={(event) => {
              void handleUserPassSubmit(event);
            }}
          >
            <Input
              type="text"
              label="Username"
              autoComplete="username"
              value={username}
              onChange={(event) => setUsername(event.target.value)}
            />
            <Input
              type="password"
              label="Password"
              autoComplete="current-password"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
            />
            <div className="marrow-auth-actions">
              <Button
                type="submit"
                variant={passkeyEnabled ? "secondary" : "primary"}
                disabled={pendingAction}
              >
                Sign in with Password
              </Button>
            </div>
          </form>
        )}

        {cliLoginEnabled && (
          <form
            className="marrow-auth-form marrow-auth-section"
            onSubmit={(event) => {
              void handleTicketSubmit(event);
            }}
          >
            <Input
              type="password"
              label="CLI Login Ticket"
              hint="Run marrow auth login to mint a single-use ticket."
              mono
              autoComplete="off"
              spellCheck={false}
              value={ticketDraft}
              onChange={(event) => setTicketDraft(event.target.value)}
            />
            <div className="marrow-auth-actions">
              <Button type="submit" variant="secondary" disabled={pendingAction}>
                Exchange Ticket
              </Button>
            </div>
          </form>
        )}

        {showFallbackBearer ? (
          <form className="marrow-auth-form" onSubmit={handleBearerSubmit}>
            <Input
              type="password"
              label="PASETO Bearer Token"
              hint="Supply v4.public.<token> for the target Capability."
              error={tokenError}
              mono
              autoComplete="off"
              spellCheck={false}
              value={tokenDraft}
              onChange={(event) => {
                setTokenDraft(event.target.value);
                if (tokenError !== undefined) {
                  setTokenError(undefined);
                }
              }}
            />
            <div className="marrow-auth-actions">
              <Button type="submit" variant="primary" disabled={pendingAction}>
                Authenticate Session
              </Button>
            </div>
          </form>
        ) : (
          <details className="marrow-auth-disclosure">
            <summary className="marrow-auth-disclosure-summary">
              Bearer Token Fallback
            </summary>
            <form
              className="marrow-auth-form marrow-auth-disclosure-body"
              onSubmit={handleBearerSubmit}
            >
              <Input
                type="password"
                label="PASETO Bearer Token"
                hint="Supply v4.public.<token> for external or dev mode."
                error={tokenError}
                mono
                autoComplete="off"
                spellCheck={false}
                value={tokenDraft}
                onChange={(event) => {
                  setTokenDraft(event.target.value);
                  if (tokenError !== undefined) {
                    setTokenError(undefined);
                  }
                }}
              />
              <div className="marrow-auth-actions">
                <Button
                  type="submit"
                  variant="secondary"
                  disabled={pendingAction}
                >
                  Authenticate Session
                </Button>
              </div>
            </form>
          </details>
        )}
      </Surface>
    </div>
  );
}
