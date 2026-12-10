import axios from "axios";
import { apiBase, deploymentPrefix } from "../utils/deployment";
import type { LoginResponse, SessionResponse, PasswordChangeContinuation, PasswordChangeProof, SecondFactorResponse, VerificationIssue } from "../types/auth";

// Only a non-secret change marker is shared across tabs. Tokens stay in memory.
const markerKey = `geoguide:session-change${deploymentPrefix}`;
const lockName = `geoguide:cookie-session${deploymentPrefix}`;
const csrf = { headers: { "X-GeoGuide-CSRF": "1" } };
export const authHTTP = axios.create({ baseURL: apiBase, withCredentials: true, timeout: 20000 });

export interface SessionSnapshot {
    token: string | null;
    expiresAt: number;
    revision: number;
    status: "unknown" | "active" | "anonymous" | "unavailable";
    error: string | null;
}

let state: SessionSnapshot = { token: null, expiresAt: 0, revision: 0, status: "unknown", error: null };
let marker: string | null = null;
let initialized = false;
let dueProof: PasswordChangeProof | null = null;
let refreshing: Promise<string | null> | null = null;
const listeners = new Set<(value: SessionSnapshot) => void>();

function publish(next: SessionSnapshot) {
    state = next;
    listeners.forEach(listener => listener(state));
}

function clear(status: SessionSnapshot["status"], error: string | null = null) {
    dueProof = null;
    publish({ token: null, expiresAt: 0, revision: state.revision + 1, status, error });
}

export const sessionSnapshot = () => state;
export function subscribeSession(listener: (value: SessionSnapshot) => void) {
    listeners.add(listener);
    listener(state);
    return () => { listeners.delete(listener); };
}

function initialize() {
    if (initialized) return;
    marker = localStorage.getItem(markerKey);
    localStorage.removeItem("token"); // Remove the obsolete persistent JWT without using it.
    initialized = true;
}

function checkMarker() {
    initialize();
    const latest = localStorage.getItem(markerKey);
    if (latest !== marker) {
        marker = latest;
        clear("anonymous", "Session changed in another tab. Sign in again or restore the session.");
        return false;
    }
    return true;
}

window.addEventListener("storage", event => {
    if (event.key === markerKey || event.key === null) {
        try { checkMarker(); } catch { clear("unavailable", "Session synchronization unavailable."); }
    }
});

function announce(kind: "changed" | "signed-out" | "uncertain") {
    const next = `${kind}:${crypto.randomUUID()}`;
    localStorage.setItem(markerKey, next);
    marker = next;
}

// A strict rotation backend cannot safely use an unlocked fallback.
async function locked<T>(operation: () => Promise<T>): Promise<T> {
    initialize();
    if (!checkMarker()) throw new Error("Session changed in another tab. Please retry.");
    if (!window.isSecureContext || !navigator.locks || !crypto.randomUUID) {
        throw new Error("Authentication requires HTTPS (or localhost) and a browser with Web Locks support.");
    }
    const expected = marker;
    return navigator.locks.request(lockName, async () => {
        if (!checkMarker() || marker !== expected) throw new Error("Session changed in another tab. Please retry.");
        return operation();
    });
}

export function pendingPasswordChange(): PasswordChangeProof | null {
    if (!dueProof || Date.parse(dueProof.expiresAt) <= Date.now()) return null;
    return { ...dueProof };
}

function acceptDue(result: PasswordChangeContinuation) {
    if (!result.requiresPasswordChange || !result.passwordChangeProof || !/^[A-Za-z0-9_-]{43}$/.test(result.passwordChangeProof) || !result.expiresAt || !Number.isFinite(Date.parse(result.expiresAt)) || Date.parse(result.expiresAt) <= Date.now()) {
        throw new Error("Invalid password change response. Sign in again.");
    }
    announce("signed-out");
    clear("anonymous");
    dueProof = { passwordChangeProof: result.passwordChangeProof, expiresAt: result.expiresAt };
}

function accept(tokens: Partial<SessionResponse>, newIdentity: boolean) {
    const expiresAt = Date.parse(tokens.accessExpiresAt ?? "");
    const sessionExpiresAt = Date.parse(tokens.sessionExpiresAt ?? "");
    if (!tokens.token || !Number.isFinite(expiresAt) || !Number.isFinite(sessionExpiresAt) || expiresAt <= Date.now() || sessionExpiresAt < expiresAt) {
        throw new Error("Invalid session response. Please sign in again.");
    }
    if (newIdentity) {
        dueProof = null;
        announce("changed");
    }
    publish({ token: tokens.token, expiresAt, revision: state.revision + Number(newIdentity), status: "active", error: null });
    return tokens.token;
}

function uncertain() {
    // A lost response may have rotated the cookie server-side. Do not retry it automatically.
    try { announce("uncertain"); } finally {
        clear("unavailable", "Session outcome is uncertain. Sign in again; the previous session may have changed.");
    }
}

export function refreshSession(): Promise<string | null> {
    if (pendingPasswordChange()) return Promise.resolve(null);
    if (refreshing) return refreshing;
    refreshing = locked(async () => {
        if (marker?.startsWith("uncertain:")) {
            clear("unavailable", "Previous session update was interrupted. Sign in again.");
            return null;
        }
        try {
            const { data } = await authHTTP.post<SessionResponse>("/auth/refresh", undefined, csrf);
            return accept(data, false);
        } catch (error) {
            if (axios.isAxiosError(error) && error.response?.status === 401) {
                announce("signed-out");
                clear("anonymous");
                return null;
            }
            // Even a server error can follow a committed Redis rotation.
            uncertain();
            throw error;
        }
    }).catch(error => {
        if (state.status !== "anonymous" && state.status !== "unavailable") {
            publish({ ...state, status: "unavailable", error: error instanceof Error ? error.message : "Unable to restore session" });
        }
        throw error;
    }).finally(() => { refreshing = null; });
    return refreshing;
}

export async function accessForRequest(): Promise<string | null> {
    if (!checkMarker()) throw new Error("Session changed in another tab. Please retry.");
    if (state.status === "unavailable") throw new Error(state.error ?? "Session unavailable");
    if (state.token && state.expiresAt <= Date.now() + 30000) {
        const token = await refreshSession();
        if (!token) throw new Error("Session expired. Sign in again.");
        return token;
    }
    return state.token;
}

export async function loginSession(credentials: import("../types/auth").LoginRequest) {
    return locked(async () => {
        let response;
        try {
            dueProof = null;
            response = await authHTTP.post<LoginResponse>("/auth/login", credentials);
            if (response.data.requiresPasswordChange) acceptDue(response.data);
            else if (!response.data.requiresTwoFactor) accept(response.data, true);
        } catch (error) {
            if (!axios.isAxiosError(error) || !error.response || error.response.status >= 500) uncertain();
            throw error;
        }
        return response;
    });
}

export async function completeSecondFactor(data: { challengeId: string; code: string }) {
    return locked(async () => {
        try {
            const response = await authHTTP.post<SecondFactorResponse>("/auth/2fa/verify", data);
            if (response.data.requiresPasswordChange) acceptDue(response.data);
            else accept(response.data, true);
            return response;
        } catch (error) {
            if (!axios.isAxiosError(error) || !error.response || error.response.status >= 500) uncertain();
            throw error;
        }
    });
}

// Do not replay password mutations, and do not send a proof under another account.
// accessForRequest can rotate a nearly expired token; do that before taking the Web Lock.
async function withPasswordChangeSession<T>(revision: number, operation: (token: string) => Promise<T>): Promise<T> {
    const token = await accessForRequest();
    if (!token || state.revision !== revision) throw new Error("Session changed. Sign in again.");
    return locked(async () => {
        if (state.revision !== revision || !state.token || state.expiresAt <= Date.now()) throw new Error("Session changed. Sign in again.");
        return operation(state.token);
    });
}

export async function startPasswordChange(currentPassword: string, revision: number) {
    return withPasswordChangeSession(revision, async token => (await authHTTP.post<PasswordChangeContinuation>("/auth/password/change/start", { currentPassword }, { headers: { Authorization: `Bearer ${token}` } })).data);
}

export async function verifyPasswordChangeFactor(challengeId: string, code: string, revision: number) {
    return withPasswordChangeSession(revision, async token => (await authHTTP.post<PasswordChangeContinuation>("/auth/password/change/verify", { challengeId, code }, { headers: { Authorization: `Bearer ${token}` } })).data);
}

export async function finishPasswordChange(proof: string, newPassword: string, revision?: number) {
    const complete = async (token?: string) => {
        try {
            await authHTTP.post("/auth/password/change", { passwordChangeProof: proof, newPassword }, token ? { headers: { Authorization: `Bearer ${token}` } } : undefined);
            announce("signed-out");
            clear("anonymous");
        } catch (error) {
            if (!axios.isAxiosError(error) || !error.response || error.response.status >= 500) uncertain();
            throw error;
        }
    };
    if (revision !== undefined) return withPasswordChangeSession(revision, complete);
    return locked(async () => {
        if (state.token || pendingPasswordChange()?.passwordChangeProof !== proof) throw new Error("Password change expired. Sign in again.");
        await complete();
    });
}

export type ContactKind = "email" | "phone";
export type ContactChangeStart = { requiresCurrentFactor: boolean; challengeId?: string; currentFactorMethod?: "email" | "sms" | "totp"; expiresAt?: string; verification?: VerificationIssue };

export async function startContactChange(kind: ContactKind, contact: string, currentPassword: string, revision: number) {
    return withPasswordChangeSession(revision, async token => (await authHTTP.post<ContactChangeStart>("/auth/contact/change/start", { kind, contact, currentPassword }, { headers: { Authorization: `Bearer ${token}` } })).data);
}

export async function verifyContactChangeCurrent(kind: ContactKind, contact: string, challengeId: string, code: string, revision: number) {
    return withPasswordChangeSession(revision, async token => (await authHTTP.post<VerificationIssue>("/auth/contact/change/verify-current", { kind, contact, challengeId, code }, { headers: { Authorization: `Bearer ${token}` } })).data);
}

export async function completeContactChange(verificationId: string, code: string, revision: number) {
    return withPasswordChangeSession(revision, async token => {
        try {
            await authHTTP.post("/auth/contact/change/complete", { verificationId, code }, { headers: { Authorization: `Bearer ${token}` } });
            announce("signed-out");
            clear("anonymous");
        } catch (error) {
            if (!axios.isAxiosError(error) || !error.response || error.response.status >= 500) uncertain();
            throw error;
        }
    });
}

export async function startPhoneVerification(phone: string, revision: number) {
    return withPasswordChangeSession(revision, async token => (await authHTTP.post<VerificationIssue & { deliveryStatus: "pending" }>("/auth/phone/start", { phone }, { headers: { Authorization: `Bearer ${token}` } })).data);
}

export async function finishPhoneVerification(verificationId: string, code: string, revision: number) {
    return withPasswordChangeSession(revision, async token => {
        try {
            await authHTTP.post("/auth/phone/verify", { verificationId, code }, { headers: { Authorization: `Bearer ${token}` } });
            announce("signed-out");
            clear("anonymous");
        } catch (error) {
            // A lost response could mean that the phone was changed and the session revoked.
            if (!axios.isAxiosError(error) || !error.response || error.response.status >= 500) uncertain();
            throw error;
        }
    });
}

export async function endSession() {
    return locked(async () => {
        try {
            await authHTTP.post("/auth/logout", undefined, { headers: { ...csrf.headers, ...(state.token ? { Authorization: `Bearer ${state.token}` } : {}) } });
        } catch (error) {
            if (!axios.isAxiosError(error) || error.response?.status !== 401) throw error;
        }
        announce("signed-out");
        clear("anonymous");
    });
}

export type FactorMethod = "none" | "email" | "totp" | "sms";
export type FactorTarget = FactorMethod | "backup_codes";
export type FactorStatus = { method: FactorMethod; totpRequired: boolean; phoneVerified: boolean };
export type FactorEnrollment = { challengeId: string; method: FactorTarget; expiresAt: string; setupUri?: string; currentFactorMethod?: Exclude<FactorMethod, "none"> };
export async function getFactorStatus(revision: number) {
    return withPasswordChangeSession(revision, async token => (await authHTTP.get<FactorStatus>("/auth/2fa/status", { headers: { Authorization: `Bearer ${token}` } })).data);
}
export async function verifyCurrentFactor(challengeId: string, method: FactorTarget, code: string, revision: number) {
    return withPasswordChangeSession(revision, async token => {
        try {
            const { data } = await authHTTP.post<{ completed: boolean; enrollment?: FactorEnrollment; backupCodes?: string[] | null }>("/auth/2fa/enrollment/verify-current", { challengeId, method, code }, { headers: { Authorization: `Bearer ${token}` } });
            if (data.completed) { announce("signed-out"); clear("anonymous"); }
            return data;
        } catch (error) {
            if ((method === "none" || method === "backup_codes") && (!axios.isAxiosError(error) || !error.response || error.response.status >= 500)) uncertain();
            throw error;
        }
    });
}
export async function startFactorEnrollment(currentPassword: string, method: FactorTarget, revision: number) {
    return withPasswordChangeSession(revision, async token => (await authHTTP.post<FactorEnrollment>("/auth/2fa/enrollment/start", { currentPassword, method }, { headers: { Authorization: `Bearer ${token}` } })).data);
}
export async function completeFactorEnrollment(challengeId: string, code: string, revision: number) {
    return withPasswordChangeSession(revision, async token => {
        try {
            const { data } = await authHTTP.post<{ backupCodes: string[] }>("/auth/2fa/enrollment/complete", { challengeId, code }, { headers: { Authorization: `Bearer ${token}` } });
            announce("signed-out");
            clear("anonymous");
            return data.backupCodes;
        } catch (error) {
            if (!axios.isAxiosError(error) || !error.response || error.response.status >= 500) uncertain();
            throw error;
        }
    });
}
