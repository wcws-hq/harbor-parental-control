// Passkey support for the browser: base64url helpers, conversion between the
// server's JSON options and the binary shapes navigator.credentials wants, and
// the small per-device settings of the sign-in screens.

export function b64urlEncode(buf: ArrayBuffer | ArrayBufferView): string {
  const bytes = buf instanceof ArrayBuffer ? new Uint8Array(buf) : new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength);
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function b64urlDecode(text: string): Uint8Array<ArrayBuffer> {
  if (!/^[A-Za-z0-9_-]*$/.test(text) || text.length % 4 === 1) throw new Error("Not base64url.");
  const bin = atob(text.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - (text.length % 4)) % 4));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

// ---------------------------------------------------------------- server options

interface DescriptorJSON {
  type: PublicKeyCredentialType;
  id: string;
  transports?: AuthenticatorTransport[];
}

/** `options` of POST /api/passkeys/register/begin. */
export interface CreationOptionsJSON {
  publicKey: Omit<PublicKeyCredentialCreationOptions, "challenge" | "user" | "excludeCredentials"> & {
    challenge: string;
    user: { id: string; name: string; displayName: string };
    excludeCredentials?: DescriptorJSON[];
  };
}

/** `options` of POST /api/login/passkey/begin. */
export interface RequestOptionsJSON {
  publicKey: Omit<PublicKeyCredentialRequestOptions, "challenge" | "allowCredentials"> & {
    challenge: string;
    allowCredentials?: DescriptorJSON[];
  };
}

const descriptor = (d: DescriptorJSON): PublicKeyCredentialDescriptor => ({ ...d, id: b64urlDecode(d.id) });

export function decodeCreationOptions(o: CreationOptionsJSON): PublicKeyCredentialCreationOptions {
  const k = o.publicKey;
  return { ...k, challenge: b64urlDecode(k.challenge), user: { ...k.user, id: b64urlDecode(k.user.id) }, excludeCredentials: k.excludeCredentials?.map(descriptor) };
}

export function decodeRequestOptions(o: RequestOptionsJSON): PublicKeyCredentialRequestOptions {
  const k = o.publicKey;
  return { ...k, challenge: b64urlDecode(k.challenge), allowCredentials: k.allowCredentials?.map(descriptor) };
}

// ---------------------------------------------------------------- credentials as JSON

// No extensions are requested, so none are reported: the server rejects
// extension outputs it did not ask for.
function common(c: PublicKeyCredential) {
  return {
    id: c.id,
    rawId: b64urlEncode(c.rawId),
    type: c.type,
    authenticatorAttachment: c.authenticatorAttachment ?? undefined,
    clientExtensionResults: {},
  };
}

/** The `credential` body of POST /api/passkeys/register/finish. */
export function creationToJSON(c: PublicKeyCredential): unknown {
  const r = c.response as AuthenticatorAttestationResponse;
  return {
    ...common(c),
    response: {
      clientDataJSON: b64urlEncode(r.clientDataJSON),
      attestationObject: b64urlEncode(r.attestationObject),
      transports: typeof r.getTransports === "function" ? r.getTransports() : undefined,
    },
  };
}

/** The `credential` body of POST /api/login/passkey/finish. */
export function assertionToJSON(c: PublicKeyCredential): unknown {
  const r = c.response as AuthenticatorAssertionResponse;
  return {
    ...common(c),
    response: {
      clientDataJSON: b64urlEncode(r.clientDataJSON),
      authenticatorData: b64urlEncode(r.authenticatorData),
      signature: b64urlEncode(r.signature),
      userHandle: r.userHandle ? b64urlEncode(r.userHandle) : undefined,
    },
  };
}

// ---------------------------------------------------------------- browser calls

export function passkeysSupported(): boolean {
  return typeof window !== "undefined" && window.isSecureContext && typeof window.PublicKeyCredential === "function" && !!navigator.credentials;
}

/** Runs navigator.credentials.create for the server's options and returns the credential as JSON. */
export async function createPasskey(options: CreationOptionsJSON): Promise<unknown> {
  const cred = await navigator.credentials.create({ publicKey: decodeCreationOptions(options) });
  if (!(cred instanceof PublicKeyCredential)) throw new Error("The device did not return a passkey.");
  return creationToJSON(cred);
}

/**
 * True when the browser can offer passkeys inside the email field's autofill
 * list, which signs in with a discoverable passkey without asking for the email.
 */
export async function conditionalPasskeysAvailable(): Promise<boolean> {
  if (!passkeysSupported() || typeof PublicKeyCredential.isConditionalMediationAvailable !== "function") return false;
  try {
    return await PublicKeyCredential.isConditionalMediationAvailable();
  } catch {
    return false;
  }
}

/**
 * Runs navigator.credentials.get for the server's options and returns the assertion as JSON.
 * A conditional request stays pending until the person picks a passkey from the autofill list.
 */
export async function getPasskey(options: RequestOptionsJSON, signal?: AbortSignal, conditional = false): Promise<unknown> {
  const cred = await navigator.credentials.get({ publicKey: decodeRequestOptions(options), signal, mediation: conditional ? "conditional" : undefined });
  if (!(cred instanceof PublicKeyCredential)) throw new Error("The device did not return a passkey.");
  return assertionToJSON(cred);
}

export interface PasskeyFailure {
  /** The person closed the prompt or it timed out; nothing to report as an error. */
  cancelled: boolean;
  message: string;
}

export function passkeyFailure(err: unknown): PasskeyFailure {
  const name = err instanceof DOMException || err instanceof Error ? err.name : "";
  if (name === "NotAllowedError" || name === "AbortError") return { cancelled: true, message: "The passkey prompt was closed or timed out." };
  if (name === "InvalidStateError") return { cancelled: false, message: "This device already has a Harbor passkey for you." };
  if (name === "NotSupportedError" || name === "SecurityError") return { cancelled: false, message: "This browser or address cannot use passkeys. Open Harbor at its normal web address in an up to date browser." };
  return { cancelled: false, message: err instanceof Error && err.message ? err.message : "Something went wrong with the passkey." };
}

// ---------------------------------------------------------------- per device storage

const SKIP = "harbor.passkey.skipped";
const LAST_EMAIL = "harbor.lastEmail";

function load(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function store(key: string, value: string): void {
  try {
    localStorage.setItem(key, value);
  } catch {
    // Storage can be blocked; the screens then simply forget it.
  }
}

/** True when the person chose Skip on the "add a passkey" prompt. */
export const passkeyPromptSkipped = (): boolean => load(SKIP) === "1";
export const skipPasskeyPrompt = (): void => store(SKIP, "1");

/** The email last used to sign in on this device, to prefill the sign-in screen. */
export const lastEmail = (): string => load(LAST_EMAIL) ?? "";
export const rememberEmail = (email: string): void => store(LAST_EMAIL, email);

/** A readable default name for this device's passkey. */
export function defaultPasskeyLabel(ua: string = typeof navigator === "undefined" ? "" : navigator.userAgent): string {
  if (/iPhone/i.test(ua)) return "iPhone";
  if (/iPad/i.test(ua)) return "iPad";
  if (/Android/i.test(ua)) return "Android phone";
  if (/Windows/i.test(ua)) return "Windows PC";
  if (/Macintosh|Mac OS X/i.test(ua)) return typeof navigator !== "undefined" && navigator.maxTouchPoints > 1 ? "iPad" : "Mac";
  if (/CrOS/i.test(ua)) return "Chromebook";
  if (/Linux/i.test(ua)) return "Linux PC";
  return "This device";
}
