import type { FormEvent } from "react";
import { useEffect, useState } from "react";
import { Fingerprint, UserCircle } from "@phosphor-icons/react";
import { api, ApiError } from "../../api/client";
import { adoptSession, signInWithPasskey } from "../../lib/passkeys";
import { errorText } from "../../lib/toast";
import { conditionalPasskeysAvailable, lastEmail, passkeyFailure, passkeysSupported } from "../../lib/webauthn";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { Mark } from "../../ui/Mark";
import "./auth.css";

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/;

/** What the server said this email can sign in with. */
interface Identified {
  email: string;
  passkey: boolean;
  password: boolean;
}

/** Which way the last step change went, so the next step slides in from that side. */
type Motion = "forward" | "back" | null;

/** What to tell the person about a failed passkey: nothing when they only closed the prompt. The server's own words win over the browser's. */
function passkeyProblem(err: unknown): { cancelled: boolean; message: string | null } {
  const failure = passkeyFailure(err);
  if (failure.cancelled) return { cancelled: true, message: null };
  return { cancelled: false, message: err instanceof ApiError ? err.message : failure.message };
}

/** Step one asks for the email, step two for the way in that the server offers for it. */
export function Login() {
  const [email, setEmail] = useState(lastEmail);
  const [identified, setIdentified] = useState<Identified | null>(null);
  const [motion, setMotion] = useState<Motion>(null);

  const identify = (next: Identified) => {
    setIdentified(next);
    setMotion("forward");
  };
  const changeEmail = () => {
    setIdentified(null);
    setMotion("back");
  };

  return (
    <div className="auth-form enter">
      <Mark size={36} />
      {identified ? (
        <MethodStep identified={identified} motion={motion} onChangeEmail={changeEmail} />
      ) : (
        <EmailStep email={email} onEmail={setEmail} motion={motion} onIdentified={identify} />
      )}
    </div>
  );
}

function EmailStep({ email, onEmail, motion, onIdentified }: { email: string; onEmail: (v: string) => void; motion: Motion; onIdentified: (next: Identified) => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // A browser that supports it lists this device's passkeys in the email field, so one
  // tap signs in without typing. The request ends when the person moves to the next step.
  useEffect(() => {
    const ctl = new AbortController();
    void conditionalPasskeysAvailable()
      .then((available) => (available && !ctl.signal.aborted ? signInWithPasskey(undefined, ctl.signal, true) : undefined))
      .catch((err: unknown) => {
        const { message } = passkeyProblem(err);
        if (message && !ctl.signal.aborted) setError(message);
      });
    return () => ctl.abort();
  }, []);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const clean = email.trim();
    if (!EMAIL_RE.test(clean)) {
      setError("Enter your email address, like name@example.org.");
      return;
    }
    setError(null);
    setBusy(true);
    try {
      const { methods } = await api.identify(clean);
      const passkey = methods.includes("passkey");
      onIdentified({ email: clean, passkey, password: methods.includes("password") || !passkey });
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <form className="auth-step" data-motion={motion} onSubmit={submit} noValidate>
      <div className="auth-intro">
        <h1 className="page-title">Sign in to Harbor</h1>
        <p className="muted">Enter the email of your parent account.</p>
      </div>
      <TextField
        label="Email"
        type="email"
        name="username"
        value={email}
        onChange={(v) => {
          onEmail(v);
          if (error) setError(null);
        }}
        error={error}
        autoComplete="username webauthn"
        inputMode="email"
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        autoFocus={email === "" || motion === "back"}
        required
      />
      <Button type="submit" variant="primary" block loading={busy} disabled={!email.trim()}>
        Continue
      </Button>
    </form>
  );
}

/** One passkey sign-in at a time. The first starts as the step opens (when `auto`), later ones on `retry`. */
function usePasskeyAttempt(email: string, auto: boolean) {
  const [round, setRound] = useState(auto ? 1 : 0);
  const [state, setState] = useState({ busy: auto, cancelled: false, message: null as string | null });

  useEffect(() => {
    if (round === 0) return;
    const ctl = new AbortController();
    signInWithPasskey(email, ctl.signal).catch((err: unknown) => {
      if (!ctl.signal.aborted) setState({ busy: false, ...passkeyProblem(err) });
    });
    return () => ctl.abort();
  }, [email, round]);

  const retry = () => {
    setState({ busy: true, cancelled: false, message: null });
    setRound((r) => r + 1);
  };
  /** Ends a pending prompt, for when the person picks the password instead. */
  const stop = () => {
    setRound(0);
    setState({ busy: false, cancelled: false, message: null });
  };
  return { ...state, retry, stop };
}

function MethodStep({ identified, motion, onChangeEmail }: { identified: Identified; motion: Motion; onChangeEmail: () => void }) {
  const { email, passkey, password } = identified;
  const passkeyUsable = passkey && passkeysSupported();
  const [view, setView] = useState<"passkey" | "password">(passkeyUsable ? "passkey" : "password");
  const [swapped, setSwapped] = useState(false);
  const attempt = usePasskeyAttempt(email, passkeyUsable);

  const swap = (next: "passkey" | "password") => {
    if (next === "password") attempt.stop();
    setView(next);
    setSwapped(true);
  };

  const panel = `auth-panel${swapped ? " enter" : ""}`;
  let intro = "Enter your password to sign in.";
  if (view === "passkey") intro = "Use Face ID, Touch ID or your device unlock. No password needed.";
  else if (!password) intro = "This account signs in with a passkey.";

  return (
    <div className="auth-step" data-motion={motion}>
      <div className="auth-intro">
        <h1 className="page-title">Sign in to Harbor</h1>
        <p className="muted">{intro}</p>
      </div>
      <div className="auth-who">
        <span className="auth-who-email">
          <UserCircle size={22} aria-hidden />
          <span>{email}</span>
        </span>
        <Button variant="ghost" size="sm" className="auth-who-change" onClick={onChangeEmail}>
          Not you? Change email
        </Button>
      </div>

      {view === "passkey" && (
        <div className={panel}>
          <Button variant="primary" block className="auth-passkey-btn" icon={<Fingerprint size={24} aria-hidden />} loading={attempt.busy} onClick={attempt.retry}>
            {attempt.cancelled || attempt.message ? "Try again" : "Sign in with passkey"}
          </Button>
          {attempt.cancelled && <p className="auth-note">The passkey prompt was closed. Try again when you are ready.</p>}
          {attempt.message && (
            <p className="field-error" role="alert">
              {attempt.message}
            </p>
          )}
          {password && (
            <div className="auth-alt">
              <Button variant="ghost" size="sm" onClick={() => swap("password")}>
                Use password instead
              </Button>
            </div>
          )}
        </div>
      )}

      {view === "password" && (
        <div className={panel}>
          {passkey && !passkeyUsable && <p className="auth-note">This browser cannot use passkeys. Open Harbor in an up to date Safari, Chrome or Edge to sign in with yours.</p>}
          {password && <PasswordForm email={email} />}
          {passkeyUsable && (
            <div className="auth-alt">
              <Button variant="ghost" size="sm" onClick={() => swap("passkey")}>
                Use passkey instead
              </Button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

function PasswordForm({ email }: { email: string }) {
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const res = await api.login({ email, password });
      await adoptSession(res.user, { passkeys: 0, passwordLogin: true });
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <form className="auth-panel" onSubmit={submit} noValidate>
      {/* Kept in the form so a password manager knows which account the password is for. */}
      <input className="sr-only" type="text" name="username" autoComplete="username" value={email} readOnly tabIndex={-1} aria-hidden />
      <TextField
        label="Password"
        type="password"
        name="password"
        value={password}
        onChange={(v) => {
          setPassword(v);
          if (error) setError(null);
        }}
        error={error}
        autoComplete="current-password"
        autoFocus
        required
      />
      <Button type="submit" variant="primary" block loading={busy} disabled={!password}>
        Sign in
      </Button>
    </form>
  );
}
