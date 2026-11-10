import type { FormEvent } from "react";
import { useEffect, useState } from "react";
import { Fingerprint, UserPlus } from "@phosphor-icons/react";
import { api, ApiError } from "../../api/client";
import type { InviteInfo } from "../../api/types";
import { navigate, useLocation } from "../../lib/router";
import { adoptSession, registerPasskey } from "../../lib/passkeys";
import { errorText, toast } from "../../lib/toast";
import { defaultPasskeyLabel, passkeyFailure, passkeysSupported, skipPasskeyPrompt } from "../../lib/webauthn";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { Skeleton } from "../../ui/Layout";
import { Mark } from "../../ui/Mark";
import "./auth.css";

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/;

type Load = { state: "loading" } | { state: "invalid" } | { state: "error"; message: string } | { state: "ready"; info: InviteInfo };

/**
 * The page behind an invitation link (`/join?token=...`). It needs no sign-in:
 * the token is what allows it. A passkey is the lead choice; a password is the
 * alternative. Either way the new parent ends up signed in on Home.
 */
export function Join() {
  const { search } = useLocation();
  const token = search.get("token") ?? "";
  const [load, setLoad] = useState<Load>(token ? { state: "loading" } : { state: "invalid" });
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (!token) return;
    let live = true;
    api.invite(token).then(
      (info) => live && setLoad(info.valid ? { state: "ready", info } : { state: "invalid" }),
      (err: unknown) => live && setLoad({ state: "error", message: errorText(err) }),
    );
    return () => {
      live = false;
    };
  }, [token, attempt]);

  let body;
  if (load.state === "loading") {
    body = (
      <div className="more-skeleton" role="status" aria-label="Checking the invitation">
        <Skeleton h={22} w="70%" />
        <Skeleton h={52} />
        <Skeleton h={52} />
        <Skeleton h={64} r={16} />
      </div>
    );
  } else if (load.state === "invalid") {
    body = (
      <div className="auth-invalid">
        <h1 className="page-title">This link no longer works</h1>
        <p className="muted">Invitation links work once and expire after 24 hours. Ask a parent who already uses Harbor to send you a new one.</p>
      </div>
    );
  } else if (load.state === "error") {
    body = (
      <div className="auth-invalid">
        <h1 className="page-title">Could not check this link</h1>
        <p className="muted">{load.message}</p>
        <Button onClick={() => { setLoad({ state: "loading" }); setAttempt((n) => n + 1); }}>Try again</Button>
      </div>
    );
  } else {
    body = <JoinForm token={token} info={load.info} />;
  }

  return (
    <main className="auth">
      <div className="auth-form enter">
        <Mark size={36} />
        {body}
      </div>
    </main>
  );
}

function JoinForm({ token, info }: { token: string; info: InviteInfo }) {
  const supported = passkeysSupported();
  const [name, setName] = useState(info.name);
  const [email, setEmail] = useState(info.email);
  const [usePassword, setUsePassword] = useState(!supported);
  const [password, setPassword] = useState("");
  const [repeat, setRepeat] = useState("");
  const [busy, setBusy] = useState<"passkey" | "password" | null>(null);
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Set once the account exists without a password: only the passkey step is left.
  const [created, setCreated] = useState<{ id: string; name: string; email: string } | null>(null);

  const detailsOk = info.reset || (name.trim().length > 0 && EMAIL_RE.test(email.trim()));
  const passwordOk = password.length >= 10 && repeat === password;

  const finish = async (user: { id: string; name: string; email: string }, hint: { passkeys: number; passwordLogin: boolean }) => {
    await adoptSession(user, hint);
    navigate("/", { replace: true });
  };

  const makePasskey = async (user: { id: string; name: string; email: string }) => {
    try {
      await registerPasskey(defaultPasskeyLabel());
      toast.show("Passkey added");
      await finish(user, { passkeys: 1, passwordLogin: false });
    } catch (err) {
      const failure = passkeyFailure(err);
      setError(err instanceof ApiError ? errorText(err) : failure.cancelled ? "The passkey prompt was closed. Your account is ready, but you still need a passkey to sign in next time." : failure.message);
      setBusy(null);
    }
  };

  const withPasskey = async () => {
    setTouched(true);
    setError(null);
    if (!detailsOk) return;
    setBusy("passkey");
    if (created) {
      await makePasskey(created);
      return;
    }
    try {
      const res = await api.acceptInvite(token, { name: name.trim(), email: email.trim() });
      setCreated(res.user);
      await makePasskey(res.user);
    } catch (err) {
      setError(errorText(err));
      setBusy(null);
    }
  };

  const withPassword = async (e: FormEvent) => {
    e.preventDefault();
    setTouched(true);
    setError(null);
    if (!detailsOk || !passwordOk) return;
    setBusy("password");
    try {
      const res = await api.acceptInvite(token, { name: name.trim(), email: email.trim(), password });
      skipPasskeyPrompt();
      await finish(res.user, { passkeys: 0, passwordLogin: true });
    } catch (err) {
      setError(errorText(err));
      setBusy(null);
    }
  };

  const skipForNow = async () => {
    if (created) await finish(created, { passkeys: 0, passwordLogin: false });
  };

  return (
    <>
      <div className="auth-welcome">
        <h1 className="page-title">{info.reset ? `Welcome back, ${info.name}` : "Welcome to Harbor"}</h1>
        <p className="muted">
          {info.reset
            ? "Choose a new way to sign in. Your old passkeys and password stop working, and any other device you were signed in on is signed out."
            : "You have been invited to help look after your family's computers. Set up how you will sign in."}
        </p>
      </div>

      {!info.reset && (
        <>
          <TextField label="Your name" value={name} onChange={setName} autoComplete="name" disabled={!!created} error={touched && !name.trim() ? "Enter your name." : null} required />
          <TextField
            label="Email"
            type="email"
            value={email}
            onChange={setEmail}
            autoComplete="email"
            inputMode="email"
            autoCapitalize="none"
            disabled={!!created}
            error={touched && !EMAIL_RE.test(email.trim()) ? "Enter a valid email address." : null}
            required
          />
        </>
      )}
      {info.reset && <span className="auth-badge">{info.email}</span>}

      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}

      {supported && (
        <Button variant="primary" block className="auth-passkey-btn" icon={<Fingerprint size={24} aria-hidden />} loading={busy === "passkey"} disabled={busy === "password"} onClick={() => void withPasskey()}>
          {created ? "Try the passkey again" : "Create a passkey"}
        </Button>
      )}
      {!supported && <p className="auth-note">This browser cannot create passkeys, so choose a password. You can add a passkey later from another browser.</p>}
      {supported && !created && !usePassword && (
        <div className="auth-alt">
          <Button variant="ghost" size="sm" onClick={() => setUsePassword(true)}>
            Use a password instead
          </Button>
        </div>
      )}
      {created && (
        <div className="auth-alt">
          <Button variant="ghost" size="sm" onClick={() => void skipForNow()}>
            Continue without a passkey
          </Button>
        </div>
      )}

      {usePassword && !created && (
        <form className="auth-stack" onSubmit={withPassword} noValidate>
          <TextField label="Password" type="password" value={password} onChange={setPassword} autoComplete="new-password" hint="At least 10 characters." error={touched && password.length < 10 ? "Use at least 10 characters." : null} required />
          <TextField label="Repeat password" type="password" value={repeat} onChange={setRepeat} autoComplete="new-password" error={repeat.length > 0 && repeat !== password ? "The passwords do not match." : null} required />
          <Button type="submit" variant={supported ? "secondary" : "primary"} block icon={<UserPlus size={20} aria-hidden />} loading={busy === "password"} disabled={busy === "passkey"}>
            {info.reset ? "Save password and sign in" : "Create account"}
          </Button>
        </form>
      )}
    </>
  );
}
