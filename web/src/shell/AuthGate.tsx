import { useEffect, useId, useState, type FormEvent } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Separator } from "@/components/ui/separator";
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
  const idPrefix = useId();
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
    <div className="flex min-h-screen items-center justify-center bg-muted/30 p-6">
      <Card
        className="w-full max-w-md shadow-sm"
        aria-label="Session Authentication"
      >
        <CardHeader className="space-y-2">
          <div className="flex items-center justify-between gap-3">
            <div className="flex items-center gap-2.5">
              <span
                className="flex size-7 items-center justify-center rounded-md bg-primary text-xs font-bold text-primary-foreground"
                aria-hidden="true"
              >
                M
              </span>
              <CardTitle className="text-lg font-semibold">
                Marrow NSoT
              </CardTitle>
            </div>
            {methods !== null && (
              <Badge variant="outline" className="font-mono text-xs">
                {methods.policy_profile}
              </Badge>
            )}
          </div>
          <CardDescription>
            {localMode
              ? "Sign in to access network inventory, IPAM, and change control."
              : "Authenticate with a PASETO v4.public Bearer token."}
          </CardDescription>
        </CardHeader>

        <CardContent className="space-y-4">
          {activeBanner !== null && (
            <StatusBanner
              tone="error"
              code={activeBanner.code}
              message={activeBanner.message}
            />
          )}

          {!methodsLoaded && (
            <p className="text-sm text-muted-foreground">
              Checking authentication methods...
            </p>
          )}

          {oidcEnabled && (
            <div className="space-y-3">
              <Button
                type="button"
                className="w-full"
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
          )}

          {userpassEnabled && (
            <form
              className="space-y-3"
              onSubmit={(event) => {
                void handleUserPassSubmit(event);
              }}
            >
              <div className="space-y-1.5">
                <Label htmlFor={`${idPrefix}-user`}>Username</Label>
                <Input
                  id={`${idPrefix}-user`}
                  type="text"
                  autoComplete="username"
                  placeholder="usr_admin"
                  value={username}
                  onChange={(event) => setUsername(event.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor={`${idPrefix}-pass`}>Password</Label>
                <Input
                  id={`${idPrefix}-pass`}
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={(event) => setPassword(event.target.value)}
                />
              </div>
              <Button
                type="submit"
                className="w-full"
                disabled={pendingAction}
              >
                Sign in with Password
              </Button>
            </form>
          )}

          {passkeyEnabled && (
            <div className="space-y-3 pt-1">
              <Separator />
              <div className="space-y-1.5">
                <Label htmlFor={`${idPrefix}-pk`}>
                  Principal ID (Optional)
                </Label>
                <Input
                  id={`${idPrefix}-pk`}
                  type="text"
                  className="font-mono"
                  autoComplete="username webauthn"
                  placeholder="Discoverable passkey"
                  value={passkeyPrincipal}
                  onChange={(event) => setPasskeyPrincipal(event.target.value)}
                />
              </div>
              {!webAuthnReady && (
                <p className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-300">
                  Passkeys require HTTPS or localhost with browser WebAuthn
                  support.
                </p>
              )}
              <Button
                type="button"
                variant={userpassEnabled ? "outline" : "default"}
                className="w-full"
                disabled={pendingAction || !webAuthnReady}
                onClick={() => {
                  void handlePasskeySignIn();
                }}
              >
                Sign in with Passkey
              </Button>
            </div>
          )}

          {cliLoginEnabled && (
            <details className="rounded-md border border-border bg-muted/30 px-3 py-2 text-xs">
              <summary className="cursor-pointer font-medium text-muted-foreground">
                CLI Login Ticket
              </summary>
              <form
                className="mt-3 space-y-2.5"
                onSubmit={(event) => {
                  void handleTicketSubmit(event);
                }}
              >
                <div className="space-y-1">
                  <Label htmlFor={`${idPrefix}-ticket`}>Single-Use Ticket</Label>
                  <Input
                    id={`${idPrefix}-ticket`}
                    type="password"
                    className="font-mono"
                    autoComplete="off"
                    spellCheck={false}
                    value={ticketDraft}
                    onChange={(event) => setTicketDraft(event.target.value)}
                  />
                </div>
                <Button
                  type="submit"
                  variant="secondary"
                  size="sm"
                  className="w-full"
                  disabled={pendingAction}
                >
                  Exchange Ticket
                </Button>
              </form>
            </details>
          )}

          {showFallbackBearer ? (
            <form className="space-y-3" onSubmit={handleBearerSubmit}>
              <div className="space-y-1.5">
                <Label htmlFor={`${idPrefix}-token`}>PASETO Bearer Token</Label>
                <Input
                  id={`${idPrefix}-token`}
                  type="password"
                  className="font-mono"
                  autoComplete="off"
                  spellCheck={false}
                  placeholder="v4.public..."
                  value={tokenDraft}
                  onChange={(event) => {
                    setTokenDraft(event.target.value);
                    if (tokenError !== undefined) {
                      setTokenError(undefined);
                    }
                  }}
                />
                {tokenError !== undefined && (
                  <p className="text-xs text-destructive" role="alert">
                    {tokenError}
                  </p>
                )}
              </div>
              <Button type="submit" className="w-full" disabled={pendingAction}>
                Authenticate Session
              </Button>
            </form>
          ) : (
            <details className="marrow-auth-disclosure rounded-md border border-border bg-muted/30 px-3 py-2 text-xs">
              <summary className="cursor-pointer font-medium text-muted-foreground">
                Bearer Token Fallback
              </summary>
              <form
                className="mt-3 space-y-2.5"
                onSubmit={handleBearerSubmit}
              >
                <div className="space-y-1">
                  <Label htmlFor={`${idPrefix}-token-fb`}>
                    PASETO Bearer Token
                  </Label>
                  <Input
                    id={`${idPrefix}-token-fb`}
                    type="password"
                    className="font-mono"
                    autoComplete="off"
                    spellCheck={false}
                    placeholder="v4.public..."
                    value={tokenDraft}
                    onChange={(event) => {
                      setTokenDraft(event.target.value);
                      if (tokenError !== undefined) {
                        setTokenError(undefined);
                      }
                    }}
                  />
                  {tokenError !== undefined && (
                    <p className="text-xs text-destructive" role="alert">
                      {tokenError}
                    </p>
                  )}
                </div>
                <Button
                  type="submit"
                  variant="secondary"
                  size="sm"
                  className="w-full"
                  disabled={pendingAction}
                >
                  Authenticate Session
                </Button>
              </form>
            </details>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
