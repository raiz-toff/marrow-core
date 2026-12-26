import { useEffect, useState, type FormEvent } from "react";
import { Button, Drawer, Input, StatusDot } from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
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
      <div className="space-y-5">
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
          <p className="text-sm text-muted-foreground">
            Loading effective ACL policy...
          </p>
        )}

        {acl !== null && (
          <>
            <div className="grid grid-cols-2 gap-3 rounded-xl border border-border bg-muted/20 p-4 text-xs">
              <div>
                <p className="text-muted-foreground">Principal ID</p>
                <p className="marrow-mono font-mono font-semibold text-foreground">
                  {acl.principal_id}
                </p>
              </div>
              <div>
                <p className="text-muted-foreground">Principal Type</p>
                <p className="font-medium text-foreground">
                  {acl.principal_type}
                </p>
              </div>
              {acl.actor_id !== undefined && acl.actor_id.length > 0 && (
                <div>
                  <p className="text-muted-foreground">Delegated Actor</p>
                  <p className="marrow-mono font-mono font-medium text-foreground">
                    {acl.actor_id}
                  </p>
                </div>
              )}
              <div>
                <p className="text-muted-foreground">Policy Profile</p>
                <p className="font-medium text-foreground">
                  {acl.policy_profile}
                </p>
              </div>
              <div className="col-span-2">
                <p className="text-muted-foreground">Session Expires</p>
                <p className="marrow-mono font-mono text-foreground">
                  {acl.expires_at}
                </p>
              </div>
            </div>

            <Card>
              <CardHeader className="border-b border-border py-3.5">
                <div className="flex items-center justify-between gap-2">
                  <CardTitle className="text-sm">Roles &amp; Scopes</CardTitle>
                  <Badge variant="secondary">{`${acl.roles.length} roles`}</Badge>
                </div>
              </CardHeader>
              <CardContent className="divide-y divide-border pt-2 text-xs">
                <div className="flex items-center justify-between gap-3 py-2.5">
                  <span className="text-muted-foreground">Roles</span>
                  <span className="font-medium text-foreground">
                    {renderScopeList(acl.roles)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3 py-2.5">
                  <span className="text-muted-foreground">
                    Allowed Namespaces
                  </span>
                  <span className="font-medium text-foreground">
                    {renderScopeList(acl.allowed_namespaces)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3 py-2.5">
                  <span className="text-muted-foreground">
                    Allowed Branches
                  </span>
                  <span className="font-medium text-foreground">
                    {renderScopeList(acl.allowed_branches)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3 py-2.5">
                  <span className="text-muted-foreground">Allowed Planes</span>
                  <span className="font-medium text-foreground">
                    {renderScopeList(acl.allowed_planes)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3 py-2.5">
                  <span className="text-muted-foreground">
                    Allowed Operations
                  </span>
                  <span className="font-medium text-foreground">
                    {renderScopeList(acl.allowed_operations)}
                  </span>
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="border-b border-border py-3.5">
                <div className="flex items-center justify-between gap-2">
                  <CardTitle className="text-sm">Approval Policies</CardTitle>
                  <StatusDot
                    status={acl.approval_policies.require_4eyes ? "ok" : "muted"}
                    label={
                      acl.approval_policies.require_4eyes
                        ? "4-Eyes Active"
                        : "4-Eyes Off"
                    }
                  />
                </div>
              </CardHeader>
              <CardContent className="divide-y divide-border pt-2 text-xs">
                <div className="flex items-center justify-between gap-3 py-2.5">
                  <span className="text-muted-foreground">Default Policy</span>
                  <span className="font-medium text-foreground">
                    {acl.approval_policies.enforce_on_admins
                      ? "Enforced on admins"
                      : "Admins bypass 4-Eyes"}
                  </span>
                </div>
                {namespaceEntries.map(([namespace, policy]) => (
                  <div
                    key={namespace}
                    className="flex items-center justify-between gap-3 py-2.5"
                  >
                    <span className="marrow-mono font-mono text-foreground">
                      {namespace}
                    </span>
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
                ))}
              </CardContent>
            </Card>

            {acl.can_revoke && (
              <Card className="border-destructive/30">
                <CardHeader className="border-b border-border py-3.5">
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle className="text-sm">
                      Emergency Principal Revoke
                    </CardTitle>
                    <StatusDot status="error" label="Admin action" />
                  </div>
                </CardHeader>
                <CardContent className="pt-4">
                  <form
                    className="space-y-4"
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
                      <div className="space-y-3 rounded-lg border border-destructive/30 bg-destructive/5 p-3">
                        <p className="text-xs text-foreground">
                          {`Confirm revocation for ${targetPrincipal.trim()}. Active sessions end immediately.`}
                        </p>
                        <div className="flex items-center justify-end gap-2">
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
                      <div className="flex justify-end">
                        <Button type="submit" variant="danger" compact>
                          Revoke Principal
                        </Button>
                      </div>
                    )}
                  </form>
                </CardContent>
              </Card>
            )}
          </>
        )}
      </div>
    </Drawer>
  );
}
