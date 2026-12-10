import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Link } from "react-router-dom";
import { useAuth } from "../contexts/AuthContext";
import { completeFactorEnrollment, sessionSnapshot, startFactorEnrollment, getFactorStatus, verifyCurrentFactor } from "../api/session";
import type { FactorEnrollment, FactorTarget, FactorStatus } from "../api/session";
import { useAuthSubmit } from "../utils/useAuthSubmit";

export default function SecuritySettingsPage() {
    const { token, isLoading } = useAuth();
    const [method, setMethod] = useState<FactorTarget>("totp");
    const [status, setStatus] = useState<FactorStatus | null>(null);
    const [statusError, setStatusError] = useState(false);
    const [statusRevision, setStatusRevision] = useState(-1);
    const [disabledFactor, setDisabledFactor] = useState(false);
    const [password, setPassword] = useState("");
    const [code, setCode] = useState("");
    const [challenge, setChallenge] = useState<FactorEnrollment | null>(null);
    const [revision, setRevision] = useState(-1);
    const [receipt, setReceipt] = useState<string[] | null>(null);
    const { busy, error, run } = useAuthSubmit();
    const currentRevision = sessionSnapshot().revision;
    useEffect(() => {
        if (!token || isLoading) return;
        let cancelled = false;
        setStatus(null); setStatusError(false);
        void getFactorStatus(currentRevision).then(value => {
            if (cancelled || sessionSnapshot().revision !== currentRevision) return;
            setStatus(value); setStatusRevision(currentRevision); setMethod("totp");
        }).catch(() => { if (!cancelled) setStatusError(true); });
        return () => { cancelled = true; };
    }, [Boolean(token), isLoading, currentRevision]);
    const activeStatus = statusRevision === currentRevision ? status : null;
    useEffect(() => {
        if (challenge && revision !== currentRevision) {
            setChallenge(null);
            setCode("");
            setPassword("");
        }
    }, [challenge, revision, currentRevision]);
    const activeChallenge = challenge && revision === currentRevision ? challenge : null;
    const submit = (event: FormEvent) => {
        event.preventDefault();
        void run(async () => {
            if (activeChallenge) {
                if (Date.parse(activeChallenge.expiresAt) <= Date.now()) throw new Error("Setup expired. Start again.");
                if (activeChallenge.currentFactorMethod) {
                    const result = await verifyCurrentFactor(activeChallenge.challengeId, activeChallenge.method, code, revision);
                    setCode("");
                    if (result.completed && activeChallenge.method === "none") { setDisabledFactor(true); setReceipt([]); setChallenge(null); return; }
                    if (result.completed && activeChallenge.method === "backup_codes") {
                        if (!Array.isArray(result.backupCodes) || result.backupCodes.length !== 10 || result.backupCodes.some(c => !/^[0-9]{8}$/.test(c))) throw new Error("Backup codes unavailable. Sign in again and regenerate them.");
                        setReceipt(result.backupCodes); setChallenge(null); return;
                    }
                    const next = result.enrollment;
                    if (!next || next.currentFactorMethod || next.method !== activeChallenge.method || !next.challengeId || !Number.isFinite(Date.parse(next.expiresAt)) || Date.parse(next.expiresAt) <= Date.now() || (next.method === "totp" && !next.setupUri?.startsWith("otpauth://totp/")) || sessionSnapshot().revision !== revision) throw new Error("Invalid setup. Start again.");
                    setChallenge(next); return;
                }
                const codes = await completeFactorEnrollment(activeChallenge.challengeId, code, revision);
                setReceipt(codes);
                setChallenge(null);
                setCode("");
            } else {
                const current = sessionSnapshot().revision;
                const result = await startFactorEnrollment(password, method, current);
                setPassword("");
                if (sessionSnapshot().revision !== current || result.method !== method || !result.challengeId || !Number.isFinite(Date.parse(result.expiresAt)) || Date.parse(result.expiresAt) <= Date.now()) throw new Error("Invalid or expired setup. Start again.");
                if (!result.currentFactorMethod && method === "totp" && (!result.setupUri || !result.setupUri.startsWith("otpauth://totp/"))) throw new Error("Invalid authenticator setup. Start again.");
                setRevision(current);
                setChallenge(result);
            }
        }, "Unable to complete factor enrollment. Sign in again if needed.");
    };
    return <div className="max-w-md mx-auto mt-10 p-6 border rounded shadow">
        <h1 className="text-heading">Security settings</h1>
        {receipt !== null ? <>
            <p>{disabledFactor ? "Two-factor authentication disabled. Sign in again." : "Two-factor authentication updated. Sign in again."}</p>
            {receipt.length > 0 && <><p className="mt-3">Save these one-time backup codes offline. They will not be displayed again.</p><ul className="font-mono grid grid-cols-2 gap-2 my-3">{receipt.map(c => <li key={c}>{c}</li>)}</ul></>}
            <Link to="/login" className="text-primary" onClick={() => setReceipt(null)}>Continue to login</Link>
        </> : isLoading ? <p>Loading…</p> : !token ? <p><Link to="/login" className="text-primary">Sign in</Link> to manage your account.</p> : !activeStatus ? <p>{statusError ? "Unable to load security settings. Reload the page." : "Loading security settings…"}</p> : <>
            <p className="mb-4">Current factor: {activeStatus.method}. {activeStatus.totpRequired ? "Your role requires TOTP. You may rotate your authenticator." : "Changing or disabling an active factor requires its confirmation."}</p>
            <form onSubmit={submit} className="space-y-4">
                {!activeChallenge ? <>
                    <label className="block">Method <select value={method} onChange={e => setMethod(e.target.value as FactorTarget)} disabled={busy}><option value="totp">{activeStatus.method === "totp" ? "Rotate authenticator" : "Authenticator (TOTP)"}</option>{activeStatus.method === "totp" && <option value="backup_codes">Regenerate backup codes</option>}{!activeStatus.totpRequired && <><option value="email" disabled={activeStatus.method === "email"}>Email code</option><option value="sms" disabled={!activeStatus.phoneVerified || activeStatus.method === "sms"}>SMS code (verified phone required)</option>{activeStatus.method !== "none" && <option value="none">Disable two-factor authentication</option>}</>}</select></label>
                    {method === "backup_codes" && <p className="text-sm">Replaces every previous backup code and signs you out of all sessions. Your authenticator stays unchanged.</p>}
                    {method === "none" && <p className="text-sm">Disabling this factor reduces account protection and signs you out of all sessions.</p>}
                    <label className="block">Current password <input type="password" autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} required disabled={busy} className="w-full" /></label>
                </> : <>
                    {activeChallenge.currentFactorMethod ? <p>{activeChallenge.currentFactorMethod === "totp" ? "Enter a fresh code from your current authenticator (not a backup code)." : `Enter the code sent to your current ${activeChallenge.currentFactorMethod === "sms" ? "verified phone" : "verified email"}.`}</p> : activeChallenge.method === "totp" ? <><p>Add this account to your authenticator manually. Keep the setup URI private.</p><label className="block">Setup URI <textarea readOnly value={activeChallenge.setupUri ?? ""} className="w-full font-mono" rows={4} /></label>{activeChallenge.setupUri && <p className="break-all text-sm">Setup key: {new URL(activeChallenge.setupUri).searchParams.get("secret")}</p>}</> : <p>{activeChallenge.method === "sms" ? "Enter the code sent to your verified phone number." : "Enter the code sent to your verified email address."}</p>}
                    <label className="block">Verification code <input type="text" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} value={code} onChange={e => setCode(e.target.value)} required disabled={busy} className="w-full" /></label>
                </>}
                {error && <div role="alert" className="error-text">{error}</div>}
                <button type="submit" disabled={busy} className="btn-primary w-full">{busy ? "Please wait…" : activeChallenge?.currentFactorMethod ? "Confirm current factor" : activeChallenge ? "Confirm new factor" : "Continue"}</button>
            </form>
            {activeChallenge && <button className="text-primary mt-3" disabled={busy} onClick={() => {setChallenge(null); setCode("");}}>Start again</button>}
            <p className="mt-4"><Link to="/profile" className="text-primary">Back to profile</Link></p>
        </>}
    </div>;
}
