// The ceremonies that talk to both the server and the browser.
import { api } from "../api/client";
import type { Passkey, SessionInfo } from "../api/types";
import { invalidate, setCache } from "./store";
import { createPasskey, getPasskey, rememberEmail } from "./webauthn";

type SessionUser = NonNullable<SessionInfo["user"]>;

/** Merges a change into the cached session of the signed-in parent. */
export function patchSession(patch: Partial<Pick<SessionInfo, "passkeys" | "passwordLogin">>): void {
  setCache<SessionInfo>("session", (prev) => (prev ? { ...prev, ...patch } : prev));
}

/**
 * Makes the app treat the parent as signed in. The session is read again so the
 * passkey count and password setting are known; the sign-in reply is the fallback.
 */
export async function adoptSession(user: SessionUser, hint?: { passkeys: number; passwordLogin: boolean }): Promise<void> {
  let session: SessionInfo;
  try {
    session = await api.session();
  } catch {
    session = { user, needsSetup: false, ...hint };
  }
  rememberEmail(user.email);
  setCache<SessionInfo>("session", () => session);
}

/** Creates a passkey on this device for the signed-in parent. Rejects if the prompt is cancelled. */
export async function registerPasskey(label: string): Promise<Passkey> {
  const { ceremony, options } = await api.passkeyRegisterBegin(label);
  const credential = await createPasskey(options);
  const res = await api.passkeyRegisterFinish(ceremony, credential);
  patchSession({ passkeys: res.passkeys, passwordLogin: res.passwordLogin });
  invalidate("passkeys");
  invalidate("users");
  return res.passkey;
}

/**
 * Signs in with a passkey. With an email the server names that account's passkeys;
 * without one the device offers any passkey it holds for Harbor. A conditional request
 * waits for the person to pick a passkey from the email field's autofill list.
 */
export async function signInWithPasskey(email?: string, signal?: AbortSignal, conditional = false): Promise<void> {
  const { ceremony, options } = await api.passkeyLoginBegin(email);
  const credential = await getPasskey(options, signal, conditional);
  const { user } = await api.passkeyLoginFinish(ceremony, credential);
  await adoptSession(user);
}

/** Confirms the signed-in parent with one of their own passkeys. Rejects if the prompt is cancelled. */
export async function confirmWithPasskey(): Promise<void> {
  const { ceremony, options } = await api.reauthPasskeyBegin();
  const credential = await getPasskey(options);
  await api.reauthPasskeyFinish(ceremony, credential);
}
