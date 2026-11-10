import type { FormEvent } from "react";
import { useState } from "react";
import { ArrowsClockwise, ClockCounterClockwise, Trash, UserPlus, Users } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { AuditEntry, InviteLink, ParentUser, SessionInfo } from "../../api/types";
import { Button, IconButton } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { EmptyState, ErrorState, Group, PageHeader, Row, SkeletonRows } from "../../ui/Layout";
import { ConfirmSheet, Sheet } from "../../ui/Sheet";
import { useAudit, useUsers } from "../../lib/data";
import { ago, dateTime, plural, userAgentLabel } from "../../lib/fmt";
import { invalidate, optimistic, peekCache } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { SendLink } from "./InstallDownload";
import "./more.css";

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/;
const FORM_ID = "more-invite-parent";
const AUDIT_PREVIEW = 6;

type InviteTarget = { kind: "new" } | { kind: "reset"; user: ParentUser };

/** How a parent can sign in, in words, and whether that needs attention. */
function signInSummary(u: ParentUser): { text: string; warn: boolean } {
  if (u.passkeys > 0 && u.passwordLogin) return { text: `${plural(u.passkeys, "passkey")} and password`, warn: false };
  if (u.passkeys > 0) return { text: plural(u.passkeys, "passkey"), warn: false };
  if (u.passwordLogin) return { text: "Password", warn: false };
  return { text: "No way to sign in yet", warn: true };
}

function describeAudit(e: AuditEntry): string {
  switch (e.kind) {
    case "login":
      return `${e.actor} signed in with ${e.detail === "passkey" ? "a passkey" : "a password"}`;
    case "passkey_added":
      return `${e.actor} added the passkey ${e.detail}`;
    case "passkey_removed":
      return `${e.actor} removed the passkey ${e.detail}`;
    case "password_login":
      return `${e.actor} turned password sign-in ${e.detail}`;
    case "invite_created":
      return `${e.actor} invited ${e.detail}`;
    case "invite_used":
      return e.detail === "sign-in reset" ? `${e.actor} used a new sign-in link` : `${e.actor} joined from an invitation`;
    case "login_reset":
      return `${e.actor} sent ${e.detail} a new sign-in link`;
    case "parent_removed":
      return `${e.actor} removed ${e.detail}`;
    case "login_failed":
      return e.attempts > 1 ? `${e.attempts} failed sign-ins for ${e.actor} and others (${e.detail})` : `Failed sign-in for ${e.actor} (${e.detail})`;
    case "reauth":
      return `${e.actor} confirmed it was them with ${e.detail === "passkey" ? "a passkey" : "a password"}`;
    case "login_alert":
      return `Repeated failed sign-ins for ${e.detail}`;
    case "session_revoked":
      return `${e.actor} signed out ${e.detail}`;
    case "signed_out_everywhere":
      return `${e.actor} signed out everywhere`;
  }
}

function InviteSheet({ target, open, onClose }: { target: InviteTarget; open: boolean; onClose: () => void }) {
  const reset = target.kind === "reset";
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [link, setLink] = useState<InviteLink | null>(null);

  const emailOk = email.trim() === "" || EMAIL_RE.test(email.trim());
  const who = target.kind === "reset" ? target.user.name : name.trim();

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setTouched(true);
    if (target.kind === "new" && (!name.trim() || !emailOk)) return;
    setBusy(true);
    setError(null);
    try {
      const made = target.kind === "reset" ? await api.resetLogin(target.user.id) : await api.createInvite({ name: name.trim(), email: email.trim() || undefined });
      setLink(made);
      invalidate("audit");
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  let footer;
  let body;
  if (link) {
    footer = (
      <div className="sheet-actions">
        <Button variant="primary" onClick={onClose}>
          Done
        </Button>
      </div>
    );
    body = (
      <div className="more-form">
        <p className="sheet-copy">
          Send this link to {who}. It works once and expires {dateTime(link.expiresAt)}. Anyone who has it can{" "}
          {reset ? "take over this account" : "join Harbor as a parent"}, so share it only with {who}.
        </p>
        <SendLink url={link.url} label="Share the link" primary shareTitle="Join Harbor" shareText={`${who}, use this link to sign in to Harbor. It works once.`} />
      </div>
    );
  } else {
    footer = (
      <div className="sheet-actions">
        <Button variant="ghost" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" form={FORM_ID} variant="primary" loading={busy}>
          {reset ? "Create link" : "Create invite link"}
        </Button>
      </div>
    );
    body = (
      <form id={FORM_ID} className="more-form" onSubmit={submit} noValidate>
        {target.kind === "reset" ? (
          <p className="sheet-copy">
            Use this when {target.user.name} lost a device or forgot how to sign in. They open the link and choose a passkey or a new password. Their old passkeys and password stop working and they are signed out everywhere.
          </p>
        ) : (
          <>
            <p className="sheet-copy">They get a link that works once and lasts 24 hours. They choose a passkey or a password themselves. Parents can see everything and change any rule.</p>
            <TextField label="Name" value={name} onChange={setName} autoComplete="off" error={touched && !name.trim() ? "Enter a name." : null} required />
            <TextField
              label="Email (optional)"
              type="email"
              value={email}
              onChange={setEmail}
              autoComplete="off"
              inputMode="email"
              autoCapitalize="none"
              hint="Filled in for them on the invite page."
              error={touched && !emailOk ? "Enter a valid email address." : null}
            />
          </>
        )}
        {error && (
          <p className="field-error" role="alert">
            {error}
          </p>
        )}
      </form>
    );
  }

  return (
    <Sheet open={open} onClose={onClose} title={link ? "Share the link" : reset ? `New sign-in link for ${target.user.name}` : "Invite a parent"} footer={footer}>
      {body}
    </Sheet>
  );
}

function AuditList() {
  const audit = useAudit();
  const [all, setAll] = useState(false);
  const rows = audit.data;
  const shown = rows && !all ? rows.slice(0, AUDIT_PREVIEW) : rows;

  return (
    <Group title="Recent account activity" note="Sign-ins, passkeys, devices and invitations. Kept for 180 days.">
      {audit.loading && <SkeletonRows count={3} />}
      {audit.error && <ErrorState compact error={audit.error} onRetry={() => void audit.reload()} />}
      {rows && rows.length === 0 && (
        <div className="more-empty-line">
          <ClockCounterClockwise size={18} aria-hidden />
          <span>Nothing yet. Sign-ins and changes will show here.</span>
        </div>
      )}
      {shown?.map((e) => (
        <Row key={e.id} title={describeAudit(e)} detail={[ago(e.ts), e.ip, userAgentLabel(e.ua)].filter(Boolean).join(", ")} />
      ))}
      {rows && rows.length > AUDIT_PREVIEW && (
        <div className="more-audit-more">
          <Button variant="ghost" size="sm" onClick={() => setAll((v) => !v)}>
            {all ? "Show less" : `Show all ${rows.length}`}
          </Button>
        </div>
      )}
    </Group>
  );
}

export function Parents() {
  const users = useUsers();
  const [invite, setInvite] = useState<InviteTarget>({ kind: "new" });
  const [inviteOpen, setInviteOpen] = useState(false);
  const [inviteKey, setInviteKey] = useState(0);
  const [removing, setRemoving] = useState<ParentUser | null>(null);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const myId = peekCache<SessionInfo>("session")?.user?.id;

  const openInvite = (target: InviteTarget) => {
    setInvite(target);
    setInviteKey((k) => k + 1);
    setInviteOpen(true);
  };

  const askRemove = (user: ParentUser) => {
    setRemoving(user);
    setConfirmOpen(true);
  };

  const remove = async () => {
    if (!removing) return;
    const target = removing;
    setConfirmOpen(false);
    try {
      await optimistic<ParentUser[], unknown>("users", (prev) => prev.filter((u) => u.id !== target.id), () => api.deleteUser(target.id));
      invalidate("audit");
      toast.show(`${target.name} removed`);
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  const list = users.data;

  return (
    <div className="more-screen">
      <PageHeader
        title="Parents"
        backTo="/more"
        actions={
          <Button size="sm" variant="secondary" icon={<UserPlus size={16} />} onClick={() => openInvite({ kind: "new" })}>
            Invite a parent
          </Button>
        }
      />
      <div className="section-stack">
        {users.loading && <SkeletonRows count={2} />}
        {users.error && <ErrorState error={users.error} onRetry={() => void users.reload()} />}
        {list && list.length === 0 && (
          <EmptyState icon={<Users size={24} />} title="No parents yet" body="Invite the people who should be able to sign in and manage Harbor." action={<Button onClick={() => openInvite({ kind: "new" })}>Invite a parent</Button>} />
        )}
        {list && list.length > 0 && (
          <Group note="Every parent can see all activity and change any rule. Use the arrows to send someone a new sign-in link.">
            {list.map((user, i) => {
              const status = signInSummary(user);
              return (
                <div key={user.id} className="enter" style={{ "--i": i } as React.CSSProperties}>
                  <Row
                    title={
                      <span className="more-name">
                        {user.name}
                        {user.id === myId && <span className="more-tag">You</span>}
                      </span>
                    }
                    detail={
                      <>
                        <span className="more-line">{user.email}</span>
                        <span className="more-line more-status" data-warn={status.warn || undefined}>
                          {status.text}
                        </span>
                      </>
                    }
                    trailing={
                      user.id === myId ? undefined : (
                        <span className="more-actions-inline">
                          <IconButton label={`Send ${user.name} a new sign-in link`} onClick={() => openInvite({ kind: "reset", user })}>
                            <ArrowsClockwise size={20} />
                          </IconButton>
                          <IconButton label={`Remove ${user.name}`} onClick={() => askRemove(user)}>
                            <Trash size={20} />
                          </IconButton>
                        </span>
                      )
                    }
                  />
                </div>
              );
            })}
          </Group>
        )}
        <AuditList />
      </div>

      <InviteSheet key={inviteKey} target={invite} open={inviteOpen} onClose={() => setInviteOpen(false)} />
      <ConfirmSheet
        open={confirmOpen}
        onClose={() => setConfirmOpen(false)}
        title={removing ? `Remove ${removing.name}?` : "Remove parent?"}
        confirmLabel="Remove"
        danger
        body="They will no longer be able to sign in. Children, computers and rules are not affected."
        onConfirm={remove}
      />
    </div>
  );
}
