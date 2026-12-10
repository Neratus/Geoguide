import { useState } from "react";
import type { FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { finishPasswordChange, pendingPasswordChange, sessionSnapshot, startPasswordChange, verifyPasswordChangeFactor } from "../api/session";
import type { PasswordChangeContinuation, PasswordChangeProof } from "../types/auth";
import { validatePassword } from "../utils/auth";
import { useAuthSubmit } from "../utils/useAuthSubmit";

export default function PasswordChangePage({ voluntary = false }: { voluntary?: boolean }) {
    const navigate = useNavigate();
    const [revision] = useState(() => sessionSnapshot().revision);
    const [proof, setProof] = useState<PasswordChangeProof | null>(() => voluntary ? null : pendingPasswordChange());
    const [challengeId, setChallengeId] = useState("");
    const [method, setMethod] = useState<PasswordChangeContinuation["secondFactorMethod"]>();
    const contactFactor = method === "email" || method === "sms";
    const [currentPassword, setCurrentPassword] = useState("");
    const [code, setCode] = useState("");
    const [password, setPassword] = useState("");
    const [confirmation, setConfirmation] = useState("");
    const { busy, error, run } = useAuthSubmit();

    function continueChange(result: PasswordChangeContinuation) {
        if (result.requiresTwoFactor && result.challengeId && !result.passwordChangeProof) {
            setChallengeId(result.challengeId);
            setMethod(result.secondFactorMethod);
            return;
        }
        if (!result.passwordChangeProof || !/^[A-Za-z0-9_-]{43}$/.test(result.passwordChangeProof) || !result.expiresAt || !Number.isFinite(Date.parse(result.expiresAt)) || Date.parse(result.expiresAt) <= Date.now()) throw new Error("Invalid password change response. Start again.");
        setChallengeId("");
        setProof({ passwordChangeProof: result.passwordChangeProof, expiresAt: result.expiresAt });
    }

    const handleSubmit = (event: FormEvent) => {
        event.preventDefault();
        void run(async () => {
            if (proof) {
                const invalid = validatePassword(password);
                if (invalid) throw new Error(invalid);
                if (password !== confirmation) throw new Error("Passwords do not match.");
                await finishPasswordChange(proof.passwordChangeProof, password, voluntary ? revision : undefined);
                setProof(null);
                setPassword("");
                setConfirmation("");
                navigate("/login", { replace: true });
            } else if (voluntary && challengeId) {
                const result = await verifyPasswordChangeFactor(challengeId, code.trim(), revision);
                setCode("");
                continueChange(result);
            } else if (voluntary) {
                const result = await startPasswordChange(currentPassword, revision);
                setCurrentPassword("");
                continueChange(result);
            }
        }, "Unable to change password. Please try again or sign in again.");
    };
    const expired = proof !== null && Date.parse(proof.expiresAt) <= Date.now();
    const unavailable = expired || (!voluntary && (!proof || !pendingPasswordChange()));

    return <div className="max-w-md mx-auto mt-10 p-6 border rounded shadow">
        <h1 className="text-heading text-center">{voluntary ? "Change password" : "Password change required"}</h1>
        {!voluntary && <p className="mb-4">Your password has expired. Set a new password before signing in again.</p>}
        {unavailable ? <p>This password change has expired or is missing. Sign in again or start a new change.</p> : <form onSubmit={handleSubmit} className="space-y-4">
            {proof ? <>
                <label className="block">New password
                    <input type="password" autoComplete="new-password" value={password} onChange={event => setPassword(event.target.value)} required disabled={busy} className="w-full" />
                </label>
                <label className="block">Confirm new password
                    <input type="password" autoComplete="new-password" value={confirmation} onChange={event => setConfirmation(event.target.value)} required disabled={busy} className="w-full" />
                </label>
                <p className="text-sm">Use at least 15 characters and no more than 72 UTF-8 bytes. All previous sessions will be revoked.</p>
            </> : challengeId ? <label className="block">{method === "sms" ? "Code sent by SMS" : method === "email" ? "Code sent to your email" : "Authenticator code or backup code"}
                <input type="text" autoComplete="one-time-code" value={code} onChange={event => setCode(event.target.value)} maxLength={contactFactor ? 6 : 72} inputMode={contactFactor ? "numeric" : "text"} required disabled={busy} className="w-full" />
            </label> : <label className="block">Current password
                <input type="password" autoComplete="current-password" value={currentPassword} onChange={event => setCurrentPassword(event.target.value)} required disabled={busy} className="w-full" />
            </label>}
            {error && <div role="alert" className="error-text">{error}</div>}
            <button type="submit" disabled={busy} className="btn-primary w-full">{busy ? "Please wait…" : proof ? "Change password" : challengeId ? "Verify" : "Continue"}</button>
        </form>}
        {voluntary && (proof || challengeId) && <button type="button" className="mt-3 text-primary" disabled={busy} onClick={() => { setProof(null); setChallengeId(""); setCurrentPassword(""); setCode(""); setPassword(""); setConfirmation(""); }}>Start again</button>}
        <p className="mt-4 text-center"><Link to={voluntary ? "/profile" : "/login"} className="text-primary">{voluntary ? "Back to profile" : "Return to login"}</Link></p>
    </div>;
}
