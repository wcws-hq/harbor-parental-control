import { useState } from "react";
import { Fingerprint } from "@phosphor-icons/react";
import { api, ApiError } from "../../api/client";
import type { SessionInfo } from "../../api/types";
import { registerPasskey } from "../../lib/passkeys";
import { useQuery } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { defaultPasskeyLabel, passkeyFailure, passkeyPromptSkipped, passkeysSupported, skipPasskeyPrompt } from "../../lib/webauthn";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { Sheet } from "../../ui/Sheet";
import "./auth.css";

/**
 * Offered once a parent is signed in without any passkey, on a device that can
 * make one. Skip is remembered per device, except for an account that has no
 * password: its passkey is the only way back in, so the offer returns.
 */
export function PasskeyPrompt() {
  const session = useQuery<SessionInfo>("session", api.session);
  const [hidden, setHidden] = useState(false);
  const [label, setLabel] = useState(() => defaultPasskeyLabel());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const s = session.data;
  const passwordless = s?.passwordLogin === false;
  const open = !hidden && !!s?.user && s.passkeys === 0 && passkeysSupported() && (passwordless || !passkeyPromptSkipped());

  const skip = () => {
    if (!passwordless) skipPasskeyPrompt();
    setHidden(true);
  };

  const create = async () => {
    setBusy(true);
    setError(null);
    try {
      await registerPasskey(label.trim() || defaultPasskeyLabel());
      toast.show("Passkey added");
    } catch (err) {
      const failure = passkeyFailure(err);
      if (!failure.cancelled) setError(err instanceof ApiError ? errorText(err) : failure.message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Sheet
      open={open}
      onClose={skip}
      title="Sign in faster with a passkey"
      footer={
        <div className="sheet-actions">
          <Button variant="ghost" onClick={skip}>
            {passwordless ? "Not now" : "Skip"}
          </Button>
          <Button variant="primary" icon={<Fingerprint size={20} aria-hidden />} loading={busy} onClick={() => void create()}>
            Create a passkey
          </Button>
        </div>
      }
    >
      <div className="auth-stack">
        <span className="passkey-prompt-icon" aria-hidden>
          <Fingerprint size={30} />
        </span>
        <p className="sheet-copy">
          {passwordless
            ? "This account has no password, so a passkey is how you sign in next time. Use Face ID, Touch ID or your device unlock."
            : "Use Face ID, Touch ID or your device unlock instead of typing your password. It takes a few seconds, and your password keeps working until you turn it off."}
        </p>
        <TextField label="Name this passkey" value={label} onChange={setLabel} maxLength={40} autoComplete="off" />
        {error && (
          <p className="field-error" role="alert">
            {error}
          </p>
        )}
      </div>
    </Sheet>
  );
}
