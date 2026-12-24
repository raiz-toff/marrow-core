import { useState, type FormEvent } from "react";
import { Button, Input, Surface } from "@marrow/ui-primitives";
import { setBearerToken } from "../api/client";
import { MarrowApiError } from "../api/errors";
import { StatusBanner } from "./StatusBanner";

export interface AuthGateProps {
  reasonCode?: string;
  reasonMessage?: string;
  onAuthenticated: () => void;
}

export function AuthGate({
  reasonCode,
  reasonMessage,
  onAuthenticated,
}: AuthGateProps) {
  const [tokenDraft, setTokenDraft] = useState("");
  const [fieldError, setFieldError] = useState<string | undefined>(undefined);

  function handleSubmit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    try {
      setBearerToken(tokenDraft);
      setTokenDraft("");
      setFieldError(undefined);
      onAuthenticated();
    } catch (err) {
      if (err instanceof MarrowApiError) {
        setFieldError(err.userMessage);
      } else {
        setFieldError(
          "UNAUTHENTICATED: Enter a non-empty PASETO v4.public Bearer token.",
        );
      }
    }
  }

  return (
    <div className="marrow-auth-backdrop">
      <Surface
        as="section"
        border="all"
        padded={false}
        className="marrow-auth-card"
        aria-label="Session Authentication"
      >
        <h1 className="marrow-auth-title">Marrow Core Host Shell</h1>
        <p className="marrow-auth-copy">
          Enter a PASETO v4.public Bearer token to start an authenticated
          session. The host shell stores this token in memory only.
        </p>

        {reasonMessage !== undefined && reasonMessage.length > 0 && (
          <StatusBanner
            tone="error"
            code={reasonCode ?? "UNAUTHENTICATED"}
            message={reasonMessage}
          />
        )}

        <form className="marrow-auth-form" onSubmit={handleSubmit}>
          <Input
            type="password"
            label="PASETO Bearer Token"
            hint="Supply v4.public.<token> for the target Capability."
            error={fieldError}
            mono
            autoComplete="off"
            spellCheck={false}
            value={tokenDraft}
            onChange={(event) => {
              setTokenDraft(event.target.value);
              if (fieldError !== undefined) {
                setFieldError(undefined);
              }
            }}
          />
          <div className="marrow-auth-actions">
            <Button type="submit" variant="primary">
              Authenticate Session
            </Button>
          </div>
        </form>
      </Surface>
    </div>
  );
}
