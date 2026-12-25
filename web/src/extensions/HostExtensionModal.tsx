import React, { useEffect, useRef } from "react";
import { Button, Drawer } from "@marrow/ui-primitives";
import "../styles/extensions.css";
import { DeclarativeRenderer } from "./DeclarativeRenderer";
import type { HostModalDescriptor, HostModalResult } from "./rpcBridge";

export interface ActiveHostModalRequest {
  readonly descriptor: HostModalDescriptor & { readonly attribution: string };
  readonly resolve: (result: HostModalResult) => void;
}

export interface HostExtensionModalProps {
  readonly request: ActiveHostModalRequest | null;
  readonly onClose: () => void;
}

export function HostExtensionModal({
  request,
  onClose,
}: HostExtensionModalProps): React.JSX.Element | null {
  const settledRequestsRef = useRef<WeakSet<ActiveHostModalRequest>>(
    new WeakSet(),
  );

  const settleOnce = (
    target: ActiveHostModalRequest,
    result: HostModalResult,
  ): boolean => {
    if (settledRequestsRef.current.has(target)) {
      return false;
    }
    settledRequestsRef.current.add(target);
    target.resolve(result);
    return true;
  };

  useEffect(() => {
    if (request === null) {
      return undefined;
    }
    const activeRequest = request;
    return () => {
      settleOnce(activeRequest, { outcome: "dismissed" });
    };
  }, [request]);

  if (request === null) {
    return null;
  }

  const { descriptor } = request;
  const cancelLabel =
    typeof descriptor.cancel_label === "string" &&
    descriptor.cancel_label.trim().length > 0
      ? descriptor.cancel_label.trim()
      : "Cancel";
  const confirmLabel =
    typeof descriptor.confirm_label === "string" &&
    descriptor.confirm_label.trim().length > 0
      ? descriptor.confirm_label.trim()
      : "Confirm";

  const handleDismiss = (): void => {
    settleOnce(request, { outcome: "dismissed" });
    onClose();
  };

  const handleCancel = (): void => {
    settleOnce(request, { outcome: "cancelled" });
    onClose();
  };

  const handleConfirm = (): void => {
    settleOnce(request, { outcome: "confirmed" });
    onClose();
  };

  return (
    <Drawer
      open={request !== null}
      title={descriptor.title}
      subtitle={descriptor.attribution}
      onClose={handleDismiss}
    >
      <div
        className="marrow-ext-proposal-sheet"
        data-testid="host-extension-modal"
      >
        <div
          className="marrow-ext-proposal-attribution"
          data-testid="host-extension-modal-attribution"
        >
          <span className="marrow-mono">{descriptor.attribution}</span>
        </div>

        <div data-testid="host-extension-modal-body">
          <DeclarativeRenderer ast={descriptor.body} />
        </div>

        <div className="marrow-ext-proposal-actions">
          <Button variant="secondary" onClick={handleCancel}>
            {cancelLabel}
          </Button>
          <Button variant="primary" onClick={handleConfirm}>
            {confirmLabel}
          </Button>
        </div>
      </div>
    </Drawer>
  );
}
