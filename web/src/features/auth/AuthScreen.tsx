import type { FormEvent } from "react";
import { useState } from "react";
import { api } from "../../api/client";
import { adoptSession } from "../../lib/passkeys";
import { errorText } from "../../lib/toast";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { Mark } from "../../ui/Mark";
import { Login } from "./Login";
import "./auth.css";

export function AuthScreen({ mode, tokenRequired = false }: { mode: "setup" | "login"; tokenRequired?: boolean }) {
  return <main className="auth">{mode === "setup" ? <Setup tokenRequired={tokenRequired} /> : <Login />}</main>;
}

function Setup({ tokenRequired }: { tokenRequired: boolean }) {
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    if (password.length < 10) {
      setError("Use at least 10 characters for the password.");
      return;
    }
    setBusy(true);
    try {
      const res = await api.setup({ name: name.trim(), email: email.trim(), password, ...(tokenRequired ? { setupToken: token.trim() } : {}) });
      await adoptSession(res.user, { passkeys: 0, passwordLogin: true });
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <form className="auth-form enter" onSubmit={submit} noValidate>
      <Mark size={36} />
      <div className="auth-intro">
        <h1 className="page-title">Set up Harbor</h1>
        <p className="muted">Create the first parent account. You can add more parents later.</p>
      </div>
      <TextField label="Your name" value={name} onChange={setName} autoComplete="name" required />
      <TextField label="Email" type="email" value={email} onChange={setEmail} autoComplete="email" inputMode="email" autoCapitalize="none" required />
      <TextField label="Password" type="password" value={password} onChange={setPassword} autoComplete="new-password" hint="At least 10 characters. You can add a passkey right after." required />
      {tokenRequired && (
        <TextField label="Setup token" type="password" value={token} onChange={setToken} autoComplete="off" autoCapitalize="none" spellCheck={false} hint="The HARBOR_SETUP_TOKEN setting of this server." required />
      )}
      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}
      <Button type="submit" variant="primary" block loading={busy} disabled={!email || !password || !name.trim() || (tokenRequired && !token)}>
        Create account
      </Button>
    </form>
  );
}
