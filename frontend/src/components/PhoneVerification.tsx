import { useState, useRef } from "react";
import { useNavigate } from "react-router-dom";
import { completeContactChange, startContactChange, verifyContactChangeCurrent, sessionSnapshot } from "../api/session";
import type { ContactKind } from "../api/session";
import type { VerificationIssue } from "../types/auth";
import { errorMessage, validOTP, verificationIssue } from "../utils/auth";

export default function PhoneVerification({ kind, contact }: { kind: ContactKind; contact: string }) {
    const [value, setValue] = useState(contact || "");
    const [password, setPassword] = useState("");
    const [current, setCurrent] = useState<{id: string; method: string} | null>(null);
    const [issue, setIssue] = useState<VerificationIssue | null>(null);
    const [code, setCode] = useState("");
    const [message, setMessage] = useState("");
    const [busy, setBusy] = useState(false);
    const pending = useRef(false);
    const revision = useRef(sessionSnapshot().revision);
    const navigate = useNavigate();
    const acceptIssue = (data: unknown) => {
        const next = verificationIssue(data);
        if (!next) throw new Error("Invalid verification response.");
        setIssue(next); setCurrent(null); setCode(""); setMessage("Code requested for the new contact.");
    };
    const start = async () => {
        if (pending.current || !password || !value.trim()) return;
        if (kind === "phone" && !/^\+[1-9][0-9]{6,14}$/.test(value.trim())) { setMessage("Use international phone format."); return; }
        pending.current = true; setBusy(true); setMessage("");
        try {
            const result = await startContactChange(kind, value.trim(), password, revision.current);
            setPassword("");
            if (result.requiresCurrentFactor) {
                if (!result.challengeId || !["email", "sms", "totp"].includes(result.currentFactorMethod || "")) throw new Error("Invalid factor response.");
                setCurrent({id: result.challengeId, method: result.currentFactorMethod!}); setCode("");
            } else acceptIssue(result.verification);
        } catch (error) { setMessage(errorMessage(error, "Unable to start contact change.")); }
        finally { setPassword(""); pending.current = false; setBusy(false); }
    };
    const verify = async () => {
        if (pending.current || (!current && !issue) || !validOTP(code)) return;
        pending.current = true; setBusy(true); setMessage("");
        try {
            if (current) acceptIssue(await verifyContactChangeCurrent(kind, value.trim(), current.id, code, revision.current));
            else if (issue) {
                await completeContactChange(issue.verificationId, code, revision.current);
                setIssue(null); setCode(""); navigate("/login", { replace: true });
            }
        } catch (error) { setMessage(errorMessage(error, "Unable to verify. If the operation expired or the response was lost, restart or sign in again.")); }
        finally { pending.current = false; setBusy(false); }
    };
    const restart = () => { setCurrent(null); setIssue(null); setCode(""); setPassword(""); setMessage(""); };
    return <section className="space-y-2">
        <label className="block font-medium" htmlFor={`secure-${kind}`}>{kind === "email" ? "Change email" : "Verify or change phone"}</label>
        <input id={`secure-${kind}`} type={kind === "email" ? "email" : "tel"} autoComplete={kind === "email" ? "email" : "tel"} value={value} disabled={busy || !!current || !!issue} onChange={e => setValue(e.target.value)} className="w-full" />
        {current || issue ? <>
            <label htmlFor={`secure-${kind}-code`}>{current ? `Confirm current ${current.method.toUpperCase()} factor (not a backup code)` : `Code sent to the new ${kind}`}</label>
            <input id={`secure-${kind}-code`} inputMode="numeric" autoComplete="one-time-code" maxLength={6} value={code} disabled={busy} onChange={e => setCode(e.target.value)} className="w-full" />
            <button type="button" className="btn-primary" disabled={busy || !validOTP(code)} onClick={() => void verify()}>Verify</button>
            <button type="button" className="btn-secondary" disabled={busy} onClick={restart}>Start again</button>
            <p className="text-sm">After confirming the new contact, sign in again. To request another code, restart with your password.</p>
        </> : <>
            <label htmlFor={`secure-${kind}-password`}>Current password</label>
            <input id={`secure-${kind}-password`} type="password" autoComplete="current-password" value={password} disabled={busy} onChange={e => setPassword(e.target.value)} className="w-full" />
            <button type="button" className="btn-secondary" disabled={busy || !password || !value.trim()} onClick={() => void start()}>Continue</button>
        </>}
        {message && <p role="status" className="text-sm">{message}</p>}
    </section>;
}
