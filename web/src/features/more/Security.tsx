import type { FormEvent } from "react";
import { useState } from "react";
import { DeviceMobile, Fingerprint, Key, Laptop, Plus, SignOut, Trash, WarningCircle } from "@phosphor-icons/react";
import { api, ApiError } from "../../api/client";
import type { ParentSession, Passkey, SessionInfo } from "../../api/types";
import { dateShort, ago } from "../../lib/fmt";
import { patchSession, registerPasskey } from "../../lib/passkeys";
import { dropSession } from "../../lib/session";
import { invalidate, optimistic, useQuery } from "../../lib/store";
import { usePasskeys, useSessions } from "../../lib/data";
import { errorText, toast } from "../../lib/toast";
import { defaultPasskeyLabel, passkeyFailure, passkeysSupported } from "../../lib/webauthn";
import { Button, IconButton } from "../../ui/Button";
import { Switch, TextField } from "../../ui/Controls";
import { Banner, EmptyState, ErrorState, Group, PageHeader, Row, SkeletonRows } from "../../ui/Layout";
import { ConfirmSheet, Sheet } from "../../ui/Sheet";
import { Setting } from "./Setting";
import "./more.css";

const ADD_FORM = "security-add-passkey";
const PASSWORD_FORM = "security-password-on";

function AddPasskeySheet({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [label, setLabel] = useState(() => defaultPasskeyLabel());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const close = () => {
    onClose();
    setError(null);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const made = await registerPasskey(label.trim() || defaultPasskeyLabel());
      toast.show(`${made.label} added`);
      onClose();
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
      onClose={close}
      title="Add a passkey"
      footer={
        <div className="sheet-actions">
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button type="submit" form={ADD_FORM} variant="primary" icon={<Fingerprint size={20} aria-hidden />} loading={busy}>
            Continue
          </Button>
        </div>
      }
    >
      <form id={ADD_FORM} className="more-form" onSubmit={submit} noValidate>
        <p className="sheet-copy">Your device will ask for Face ID, Touch ID or your unlock method. If it syncs passkeys, such as iCloud Keychain or Google Password Manager, the passkey also works on your other devices.</p>
        <TextField label="Name" value={label} onChange={setLabel} maxLength={40} autoComplete="off" hint="So you can tell your passkeys apart." />
        {error && (
          <p className="field-error" role="alert">
            {error}
          </p>
        )}
      </form>
    </Sheet>
  );
}

function PasswordOnSheet({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [password, setPassword] = useState("");
  const [repeat, setRepeat] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const ready = password.length >= 10 && repeat === password;

  const close = () => {
    onClose();
    setPassword("");
    setRepeat("");
    setError(null);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!ready) return;
    setBusy(true);
    setError(null);
    try {
      await api.setPasswordLogin({ enabled: true, password });
      patchSession({ passwordLogin: true });
      invalidate("sessions");
      toast.show("Password sign-in is on");
      close();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Sheet
      open={open}
      onClose={close}
      title="Turn on password sign-in"
      footer={
        <div className="sheet-actions">
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button type="submit" form={PASSWORD_FORM} variant="primary" loading={busy} disabled={!ready}>
            Turn on
          </Button>
        </div>
      }
    >
      <form id={PASSWORD_FORM} className="more-form" onSubmit={submit} noValidate>
        <p className="sheet-copy">Choose a new password. Your old one was erased when you turned this off. Your other signed-in devices will be signed out.</p>
        <TextField label="New password" type="password" value={password} onChange={setPassword} autoComplete="new-password" hint="At least 10 characters." error={password.length > 0 && password.length < 10 ? "Use at least 10 characters." : null} required />
        <TextField label="Repeat new password" type="password" value={repeat} onChange={setRepeat} autoComplete="new-password" error={repeat.length > 0 && repeat !== password ? "The passwords do not match." : null} required />
        {error && (
          <p className="field-error" role="alert">
            {error}
          </p>
        )}
      </form>
    </Sheet>
  );
}

function passkeyDetail(p: Passkey): string {
  return `Added ${dateShort(p.createdAt)}, ${p.lastUsedAt ? `last used ${ago(p.lastUsedAt)}` : "never used"}`;
}

const isPhone = (device: string): boolean => /iPhone|iPad|Android/.test(device);

export function Security() {
  const passkeys = usePasskeys();
  const session = useQuery<SessionInfo>("session", api.session);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<Passkey | null>(null);
  const [removeOpen, setRemoveOpen] = useState(false);
  const [turnOff, setTurnOff] = useState(false);
  const [turnOn, setTurnOn] = useState(false);
  const sessions = useSessions();
  const [revoking, setRevoking] = useState<ParentSession | null>(null);
  const [revokeOpen, setRevokeOpen] = useState(false);
  const [signOutAllOpen, setSignOutAllOpen] = useState(false);

  const supported = passkeysSupported();
  const list = passkeys.data;
  const sessionList = sessions.data;
  const passwordOn = session.data?.passwordLogin !== false;
  const onlyWay = !passwordOn && list?.length === 1;

  const askRemove = (p: Passkey) => {
    setRemoving(p);
    setRemoveOpen(true);
  };

  const remove = async () => {
    if (!removing) return;
    const target = removing;
    setRemoveOpen(false);
    try {
      await optimistic<Passkey[], unknown>("passkeys", (prev) => prev.filter((p) => p.id !== target.id), () => api.deletePasskey(target.id));
      patchSession({ passkeys: Math.max(0, (list?.length ?? 1) - 1) });
      invalidate("users");
      toast.show(`${target.label} removed`);
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  const switchOff = async () => {
    try {
      await api.setPasswordLogin({ enabled: false });
      patchSession({ passwordLogin: false });
      invalidate("users");
      setTurnOff(false);
      toast.show("Password sign-in is off");
    } catch (err) {
      setTurnOff(false);
      toast.error(errorText(err));
    }
  };

  const askRevoke = (s: ParentSession) => {
    setRevoking(s);
    setRevokeOpen(true);
  };

  const revoke = async () => {
    if (!revoking) return;
    const target = revoking;
    try {
      await optimistic<ParentSession[], unknown>("sessions", (prev) => prev.filter((s) => s.id !== target.id), () => api.revokeSession(target.id));
    } catch (err) {
      setRevokeOpen(false);
      toast.error(errorText(err));
      invalidate("sessions");
      return;
    }
    setRevokeOpen(false);
    if (target.current) {
      dropSession();
      return;
    }
    invalidate("audit");
    toast.show(`${target.device} signed out`);
  };

  const signOutEverywhere = async () => {
    try {
      await api.signOutEverywhere();
    } catch (err) {
      setSignOutAllOpen(false);
      toast.error(errorText(err));
      return;
    }
    dropSession();
  };

  return (
    <div className="more-screen">
      <PageHeader
        title="Security"
        backTo="/more"
        actions={
          supported ? (
            <Button size="sm" variant="secondary" icon={<Plus size={16} />} onClick={() => setAdding(true)}>
              Add a passkey
            </Button>
          ) : undefined
        }
      />
      <div className="section-stack">
        {!supported && (
          <Banner tone="neutral" icon={<WarningCircle size={20} />} title="Passkeys are not available here">
            This browser or address cannot create passkeys. Open Harbor at its normal web address in an up to date Safari, Chrome or Edge.
          </Banner>
        )}

        {passkeys.loading && <SkeletonRows count={2} />}
        {passkeys.error && <ErrorState error={passkeys.error} onRetry={() => void passkeys.reload()} />}
        {list && list.length === 0 && (
          <EmptyState
            icon={<Fingerprint size={24} />}
            title="No passkeys yet"
            body="A passkey lets you sign in with Face ID, Touch ID or your device unlock. Nothing to type and nothing to remember."
            action={supported ? <Button variant="primary" onClick={() => setAdding(true)}>Add a passkey</Button> : undefined}
          />
        )}
        {list && list.length > 0 && (
          <Group title="Your passkeys" note={onlyWay ? "This is your only way to sign in. Turn password sign-in back on before you remove it." : "Each passkey signs only you in."}>
            {list.map((p, i) => (
              <div key={p.id} className="enter" style={{ "--i": i } as React.CSSProperties}>
                <Row
                  icon={<Fingerprint size={22} />}
                  title={
                    <span className="more-name">
                      {p.label}
                      {p.synced && <span className="more-tag">Synced</span>}
                    </span>
                  }
                  detail={passkeyDetail(p)}
                  trailing={
                    <IconButton label={`Remove ${p.label}`} disabled={onlyWay} onClick={() => askRemove(p)}>
                      <Trash size={20} />
                    </IconButton>
                  }
                />
              </div>
            ))}
          </Group>
        )}

        <Group note="Turning this off stops Harbor accepting your password on every device. You sign in with a passkey only.">
          <Setting
            title="Password sign-in"
            description={
              passwordOn
                ? list && list.length === 0
                  ? "On. Add a passkey first if you want to turn it off."
                  : "On. Turn it off to sign in with a passkey only."
                : "Off. Only your passkeys can sign you in."
            }
            control={
              <Switch
                checked={passwordOn}
                label="Password sign-in"
                disabled={passwordOn ? !list || list.length === 0 : false}
                onChange={(on) => (on ? setTurnOn(true) : setTurnOff(true))}
              />
            }
          />
        </Group>

        {passwordOn && (
          <Group>
            <Row to="/more/password" icon={<Key size={22} />} title="Change password" />
          </Group>
        )}

        {sessions.loading && <SkeletonRows count={2} />}
        {sessions.error && <ErrorState compact error={sessions.error} onRetry={() => void sessions.reload()} />}
        {sessionList && sessionList.length > 0 && (
          <>
            <Group title="Active sessions" note="Each browser signed in to your account. Revoke a session to sign that device out.">
              {sessionList.map((s, i) => (
                <div key={s.id} className="enter" style={{ "--i": i } as React.CSSProperties}>
                  <Row
                    icon={isPhone(s.device) ? <DeviceMobile size={22} /> : <Laptop size={22} />}
                    title={
                      <span className="more-name">
                        {s.device}
                        {s.current && <span className="more-tag">This device</span>}
                      </span>
                    }
                    detail={
                      <>
                        {s.ip && <span className="more-line">{s.ip}</span>}
                        <span className="more-line">Last used {ago(s.lastUsedAt)}</span>
                      </>
                    }
                    trailing={
                      <Button size="sm" onClick={() => askRevoke(s)}>
                        Revoke
                      </Button>
                    }
                  />
                </div>
              ))}
            </Group>
            <Group note="Ends every session of yours, on every device, including this one.">
              <Row danger icon={<SignOut size={22} />} title="Sign out everywhere" onClick={() => setSignOutAllOpen(true)} />
            </Group>
          </>
        )}
      </div>

      <AddPasskeySheet open={adding} onClose={() => setAdding(false)} />
      <PasswordOnSheet open={turnOn} onClose={() => setTurnOn(false)} />
      <ConfirmSheet
        open={removeOpen}
        onClose={() => setRemoveOpen(false)}
        title={removing ? `Remove ${removing.label}?` : "Remove passkey?"}
        confirmLabel="Remove"
        danger
        body={
          list?.length === 1
            ? "This is your last passkey. After you remove it you sign in with your password."
            : "You will no longer be able to sign in with it on that device. Your other passkeys keep working."
        }
        onConfirm={remove}
      />
      <ConfirmSheet
        open={revokeOpen}
        onClose={() => setRevokeOpen(false)}
        title={revoking ? `Revoke ${revoking.device}?` : "Revoke session?"}
        confirmLabel="Revoke"
        danger
        body={
          revoking?.current
            ? "This is the device you are using. It will be signed out and you will go back to the sign-in screen."
            : "That device will be signed out and has to sign in again."
        }
        onConfirm={revoke}
      />
      <ConfirmSheet
        open={signOutAllOpen}
        onClose={() => setSignOutAllOpen(false)}
        title="Sign out everywhere?"
        confirmLabel="Sign out everywhere"
        danger
        body="Every device signed in to your account is signed out, including this one. You will need to sign in again."
        onConfirm={signOutEverywhere}
      />
      <ConfirmSheet
        open={turnOff}
        onClose={() => setTurnOff(false)}
        title="Turn off password sign-in?"
        confirmLabel="Turn off"
        danger
        body={
          <>
            <p>Harbor will stop accepting your password, on every device. You will sign in with a passkey only, and your old password is erased.</p>
            <p>You are not locked out as long as one of your passkeys works. Try it on the devices you use first. If you ever lose them, another parent can send you a new sign-in link from More, Parents.</p>
          </>
        }
        onConfirm={switchOff}
      />
    </div>
  );
}
