import type { FormEvent } from "react";
import { useEffect, useRef, useState } from "react";
import { Fingerprint } from "@phosphor-icons/react";
import { api, ApiError, onReauthRequired } from "../../api/client";
import type { SessionInfo } from "../../api/types";
import { confirmWithPasskey } from "../../lib/passkeys";
import { useQuery } from "../../lib/store";
import { errorText } from "../../lib/toast";
import { passkeyFailure, passkeysSupported } from "../../lib/webauthn";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { Sheet } from "../../ui/Sheet";
import "./auth.css";

interface Waiting {
  answer: Promise<boolean>;
  settle: (confirmed: boolean) => void;
}

/**
 * Asks the signed-in parent for their password or a passkey when the server
 * answers an action with 403 reauth_required. Whatever asked is repeated once
 * after the parent confirms; closing the sheet leaves it undone. Several
 * actions that ask at once share one sheet.
 */
export function ReauthSheet() {
  const session = useQuery<SessionInfo>("session", api.session);
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState<"password" | "passkey" | null>(null);
  const [error, setError] = useState<string | null>(null);
  const waiting = useRef<Waiting | null>(null);

  useEffect(() => {
    onReauthRequired(() => {
      if (!waiting.current) {
        let settle: Waiting["settle"] = () => {};
        const answer = new Promise<boolean>((resolve) => {
          settle = resolve;
        });
        waiting.current = { answer, settle };
        setPassword("");
        setError(null);
        setOpen(true);
      }
      return waiting.current.answer;
    });
    return () => onReauthRequired(null);
  }, []);

  const finish = (confirmed: boolean) => {
    waiting.current?.settle(confirmed);
    waiting.current = null;
    setOpen(false);
  };

  const s = session.data;
  const canPassword = s?.passwordLogin !== false;
  const canPasskey = (s?.passkeys ?? 0) > 0 && passkeysSupported();

  const withPassword = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!password || busy) return;
    setBusy("password");
    setError(null);
    try {
      await api.reauth(password);
      finish(true);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(null);
    }
  };

  const withPasskey = async () => {
    if (busy) return;
    setBusy("passkey");
    setError(null);
    try {
      await confirmWithPasskey();
      finish(true);
    } catch (err) {
      const failure = passkeyFailure(err);
      if (!failure.cancelled) setError(err instanceof ApiError ? errorText(err) : failure.message);
    } finally {
      setBusy(null);
    }
  };

  return (
    <Sheet
      open={open}
      onClose={() => finish(false)}
      title="Confirm it is you"
      footer={
        <div className="sheet-actions">
          <Button variant="ghost" onClick={() => finish(false)}>
            Cancel
          </Button>
          {canPassword ? (
            <Button variant="primary" loading={busy === "password"} disabled={!password} onClick={() => void withPassword()}>
              Confirm
            </Button>
          ) : (
            <Button variant="primary" icon={<Fingerprint size={20} aria-hidden />} loading={busy === "passkey"} disabled={!canPasskey} onClick={() => void withPasskey()}>
              Use passkey
            </Button>
          )}
        </div>
      }
    >
      <form className="auth-stack" onSubmit={(e) => void withPassword(e)} noValidate>
        <p className="sheet-copy">
          This changes who can get into your account, so Harbor asks again.{" "}
          {canPassword ? "Enter your password" : "Use your passkey"}
          {canPassword && canPasskey ? " or use a passkey." : "."}
        </p>
        {canPassword && <TextField label="Password" type="password" value={password} onChange={setPassword} autoComplete="current-password" required />}
        {canPassword && canPasskey && (
          <Button variant="secondary" icon={<Fingerprint size={20} aria-hidden />} loading={busy === "passkey"} onClick={() => void withPasskey()}>
            Use a passkey instead
          </Button>
        )}
        {!canPassword && !canPasskey && <p className="field-error">This browser cannot use passkeys. Open Harbor on a device that has one of your passkeys.</p>}
        {error && (
          <p className="field-error" role="alert">
            {error}
          </p>
        )}
      </form>
    </Sheet>
  );
}
