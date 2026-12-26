import { useEffect, useState, type FormEvent } from "react";
import { Button, Drawer, Input, StatusDot } from "@marrow/ui-primitives";
import { getEffectiveAcl, revokePrincipal } from "../api/client";
import { MarrowApiError } from "../api/errors";
import type { EffectiveAclResponse } from "../api/types";
import { StatusBanner } from "../shell/StatusBanner";

export interface EffectiveAclDrawerProps {
  open: boolean;
  onClose: () => void;
  onPrincipalRevoked?: (principalId: string) => void;
}

function renderScopeList(values: ReadonlyArray<string>): string {
  return values.length > 0 ? values.join(", ") : "None";
}

export function EffectiveAclDrawer({
  open,
  onClose,
  onPrincipalRevoked,
}: EffectiveAclDrawerProps) {
  const [acl, setAcl] = useState<EffectiveAclResponse | null>(null);
  const [loading, setLoading] = useState<boolean>(false);
  const [errorBanner, setErrorBanner] = useState<{
    code: string;
    message: string;
  } | null>(null);
  const [noticeBanner, setNoticeBanner] = useState<{
    code: string;
    message: string;
  } | null>(null);

  const [targetPrincipal, setTargetPrincipal] = useState<string>("");
  const [revokeReason, setRevokeReason] = useState<string>("");
  const [confirmingRevoke, setConfirmingRevoke] = useState<boolean>(false);
  const [revoking, setRevoking] = useState<boolean>(false);

  useEffect(() => {
    if (!open) {
      return;
    }
    let cancelled = false;
    const ac = new AbortController();
    setLoading(true);
    setErrorBanner(null);
    setNoticeBanner(null);
    setConfirmingRevoke(false);

    async function loadAcl(): Promise<void> {
      try {
        const res = await getEffectiveAcl({ signal: ac.signal });
        if (!cancelled) {
          setAcl(res);
        }
      } catch (err) {
        if (!cancelled) {
          if (err instanceof MarrowApiError) {
            setErrorBanner({ code: err.code, message: err.userMessage });
          } else {
            setErrorBanner({
              code: "ACL_LOAD_FAILED",
              message:
                "ACL_LOAD_FAILED: The host shell could not load effective ACLs.",
            });
          }
        }
      } finally {
        if (!cancelled) {
          setLoading(false);
        }
      }
    }

    void loadAcl();
    return () => {
      cancelled = true;
      ac.abort();
    };
  }, [open]);

  function handleRequestConfirm(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const trimmed = targetPrincipal.trim();
    if (trimmed.length === 0) {
      setErrorBanner({
        code: "INVALID_PRINCIPAL",
        message: "INVALID_PRINCIPAL: Enter a principal ID to revoke.",
      });
      return;
    }
    setErrorBanner(null);
    setConfirmingRevoke(true);
  }

  async function handleConfirmRevoke(): Promise<void> {
    const trimmed = targetPrincipal.trim();
    if (trimmed.length === 0 || revoking) {
      return;
    }
    setRevoking(true);
    setErrorBanner(null);
    setNoticeBanner(null);
    try {
      const reason = revokeReason.trim();
      const res = await revokePrincipal({
        principal_id: trimmed,
        ...(reason.length > 0 ? { reason } : {}),
      });
      setConfirmingRevoke(false);
      setTargetPrincipal("");
      setRevokeReason("");
      setNoticeBanner({
        code: "PRINCIPAL_REVOKED",
        message: `PRINCIPAL_REVOKED: Revoked ${res.principal_id}. Tokens before ${res.min_issued_at} fail.`,
      });
      onPrincipalRevoked?.(res.principal_id);
    } catch (err) {
      if (err instanceof MarrowApiError) {
        setErrorBanner({ code: err.code, message: err.userMessage });
      } else {
        setErrorBanner({
          code: "REVOKE_FAILED",
          message: "REVOKE_FAILED: Principal revocation failed. Retry action.",
        });
      }
    } finally {
      setRevoking(false);
    }
  }

  const namespaceEntries = Object.entries(
    acl?.approval_policies.namespaces ?? {},
  );

  return (
    <Drawer
      open={open}
      title="Effective Access Policy"
      subtitle={acl ? `${acl.principal_id} · ${acl.policy_profile}` : undefined}
      onClose={onClose}
    >
      <div className="marrow-drawer-stack">
        {errorBanner !== null && (
          <StatusBanner
            tone="error"
            code={errorBanner.code}
            message={errorBanner.message}
          />
        )}

        {noticeBanner !== null && (
          <StatusBanner
            tone="ok"
            code={noticeBanner.code}
            message={noticeBanner.message}
          />
        )}

        {loading && acl === null && (
          <p className="marrow-muted-meta">Loading effective ACL policy...</p>
        )}

        {acl !== null && (
          <>
            <div className="marrow-drawer-meta">
              <div className="marrow-meta-pair">
                <span className="marrow-meta-key">Principal ID</span>
                <span className="marrow-meta-val">{acl.principal_id}</span>
              </div>
              <div className="marrow-meta-pair">
                <span className="marrow-meta-key">Principal Type</span>
                <span className="marrow-meta-val">{acl.principal_type}</span>
              </div>
              {acl.actor_id !== undefined && acl.actor_id.length > 0 && (
                <div className="marrow-meta-pair">
                  <span className="marrow-meta-key">Delegated Actor</span>
                  <span className="marrow-meta-val">{acl.actor_id}</span>
                </div>
              )}
              <div className="marrow-meta-pair">
                <span className="marrow-meta-key">Policy Profile</span>
                <span className="marrow-meta-val">{acl.policy_profile}</span>
              </div>
              <div className="marrow-meta-pair">
                <span className="marrow-meta-key">Session Expires</span>
                <span className="marrow-meta-val">{acl.expires_at}</span>
              </div>
            </div>

            <div className="marrow-plane-card">
              <div className="marrow-plane-header">
                <span className="marrow-field-name">Roles and Scopes</span>
                <span className="marrow-kbd-hint">
                  {acl.roles.length} roles
                </span>
              </div>
              <div className="marrow-field-list">
                <div className="marrow-field-row">
                  <span className="marrow-field-name">Roles</span>
                  <span className="marrow-field-value">
                    {renderScopeList(acl.roles)}
                  </span>
                </div>
                <div className="marrow-field-row">
                  <span className="marrow-field-name">Allowed Namespaces</span>
                  <span className="marrow-field-value">
                    {renderScopeList(acl.allowed_namespaces)}
                  </span>
                </div>
                <div className="marrow-field-row">
                  <span className="marrow-field-name">Allowed Branches</span>
                  <span className="marrow-field-value">
                    {renderScopeList(acl.allowed_branches)}
                  </span>
                </div>
                <div className="marrow-field-row">
                  <span className="marrow-field-name">Allowed Planes</span>
                  <span className="marrow-field-value">
                    {renderScopeList(acl.allowed_planes)}
                  </span>
                </div>
                <div className="marrow-field-row">
                  <span className="marrow-field-name">Allowed Operations</span>
                  <span className="marrow-field-value">
                    {renderScopeList(acl.allowed_operations)}
                  </span>
                </div>
              </div>
            </div>

            <div className="marrow-plane-card">
              <div className="marrow-plane-header">
                <span className="marrow-field-name">Approval Policies</span>
                <StatusDot
                  status={acl.approval_policies.require_4eyes ? "ok" : "muted"}
                  label={
                    acl.approval_policies.require_4eyes
                      ? "4-Eyes Active"
                      : "4-Eyes Off"
                  }
                />
              </div>
              <div className="marrow-field-list">
                <div className="marrow-field-row">
                  <div className="marrow-field-top">
                    <span className="marrow-field-name">Default Policy</span>
                    <span className="marrow-field-value">
                      {acl.approval_policies.enforce_on_admins
                        ? "Enforced on admins"
                        : "Admins bypass 4-Eyes"}
                    </span>
                  </div>
                </div>
                {namespaceEntries.map(([namespace, policy]) => (
                  <div key={namespace} className="marrow-field-row">
                    <div className="marrow-field-top">
                      <span className="marrow-field-name">{namespace}</span>
                      <StatusDot
                        status={policy.require_4eyes ? "ok" : "muted"}
                        label={
                          policy.require_4eyes
                            ? policy.enforce_on_admins
                              ? "4-Eyes (incl. admins)"
                              : "4-Eyes (admin bypass)"
                            : "Standard"
                        }
                      />
                    </div>
                  </div>
                ))}
              </div>
            </div>

            {acl.can_revoke && (
              <div className="marrow-plane-card">
                <div className="marrow-plane-header">
                  <span className="marrow-field-name">
                    Emergency Principal Revoke
                  </span>
                  <StatusDot status="error" label="Admin action" />
                </div>
                <form
                  className="marrow-acl-revoke-form"
                  onSubmit={handleRequestConfirm}
                >
                  <Input
                    type="text"
                    label="Target Principal ID"
                    hint="Revokes all active tokens for this principal."
                    mono
                    autoComplete="off"
                    value={targetPrincipal}
                    onChange={(event) => {
                      setTargetPrincipal(event.target.value);
                      setConfirmingRevoke(false);
                    }}
                  />
                  <Input
                    type="text"
                    label="Revocation Reason (Optional)"
                    value={revokeReason}
                    onChange={(event) => setRevokeReason(event.target.value)}
                  />
                  {confirmingRevoke ? (
                    <div className="marrow-acl-confirm">
                      <p className="marrow-muted-meta">
                        {`Confirm revocation for ${targetPrincipal.trim()}. Active sessions end immediately.`}
                      </p>
                      <div className="marrow-auth-actions">
                        <Button
                          type="button"
                          variant="ghost"
                          compact
                          disabled={revoking}
                          onClick={() => setConfirmingRevoke(false)}
                        >
                          Cancel
                        </Button>
                        <Button
                          type="button"
                          variant="danger"
                          compact
                          disabled={revoking}
                          onClick={() => {
                            void handleConfirmRevoke();
                          }}
                        >
                          Confirm Revoke
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <div className="marrow-auth-actions">
                      <Button type="submit" variant="danger" compact>
                        Revoke Principal
                      </Button>
                    </div>
                  )}
                </form>
              </div>
            )}
          </>
        )}
      </div>
    </Drawer>
  );
}
