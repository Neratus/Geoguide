import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { resendVerification, verifyContact } from "../api/auth";
import { authError, validOTP, validatePassword, verificationIssue } from "../utils/auth";
import { useAuthSubmit } from "../utils/useAuthSubmit";

export default function VerifyPage() {
    const location = useLocation();
    const navigate = useNavigate();
    const issue = verificationIssue(location.state);
    const [step, setStep] = useState<"code" | "password">("code");
    const [code, setCode] = useState("");
    const [password, setPassword] = useState("");
    const [confirmation, setConfirmation] = useState("");
    const [notice, setNotice] = useState("Check your email for the code. Delivery may take a moment.");
    const [now, setNow] = useState(Date.now);
    const { busy, error, setError, run } = useAuthSubmit();
    useEffect(() => {
        const timer = window.setInterval(() => setNow(Date.now()), 1000);
        return () => window.clearInterval(timer);
    }, []);

    if (!issue) return <div className="max-w-md mx-auto mt-10 p-6 border rounded">
        <h1 className="text-heading">Verify email</h1>
        <p>No verification request found. Recover access using your email.</p>
        <Link to="/login?recover=1" className="text-primary">Recover access</Link>
    </div>;

    const remaining = Math.max(0, Math.ceil((Date.parse(issue.resendAfter) - now) / 1000));
    const expired = Date.parse(issue.expiresAt) <= now;
    const next = (e: FormEvent) => {
        e.preventDefault();
        if (busy || expired) return;
        if (!validOTP(code)) { setError("Enter a six-digit code."); return; }
        setError("");
        setStep("password");
    };
    const back = () => {
        setError(""); setPassword(""); setConfirmation(""); setStep("code");
    };
    const handleSubmit = (e: FormEvent) => {
        e.preventDefault();
        void run(async () => {
            if (!validOTP(code)) throw new Error("Enter a six-digit code.");
            const invalid = validatePassword(password);
            if (invalid) throw new Error(invalid);
            if (password !== confirmation) throw new Error("Passwords do not match.");
            try {
                await verifyContact({ verificationId: issue.verificationId, code, newPassword: password });
            } catch (err) {
                if (["INVALID_VERIFICATION_CODE", "VERIFICATION_EXPIRED"].includes(authError(err).code ?? "")) {
                    setCode(""); setPassword(""); setConfirmation(""); setStep("code");
                }
                throw err;
            }
            setCode(""); setPassword(""); setConfirmation("");
            navigate("/login", { replace: true });
        }, "Verification failed");
    };
    const resend = () => void run(async () => {
        const { data } = await resendVerification(issue.verificationId);
        const next = verificationIssue(data);
        if (!next) throw new Error("Invalid response. Recover access using your email.");
        setCode(""); setPassword(""); setConfirmation(""); setStep("code");
        setNow(Date.now());
        setNotice("A new code has been queued. The old code is no longer valid.");
        navigate("/verify", { state: next, replace: true });
    }, "Unable to request a new code. Recover access if necessary.");

    return <div className="max-w-md mx-auto mt-10 p-6 border rounded">
        <h1 className="text-heading text-center">{step === "code" ? "Verify Email" : "Set Password"}</h1>
        <p className="text-sm text-center mt-2">Step {step === "code" ? 2 : 3} of 3</p>
        <p role="status" className="mt-4 text-sm">{expired ? "The code has expired. Request a new one." : notice}</p>
        {step === "code" ? <form key="code" onSubmit={next} className="space-y-4 mt-4">
            <label className="block">Verification code<input type="text" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} value={code} onChange={e => setCode(e.target.value)} required disabled={busy || expired} className="w-full text-center text-2xl" /></label>
            <button type="submit" disabled={busy || expired || !validOTP(code)} className="btn-primary w-full">Continue</button>
        </form> : <form key="password" onSubmit={handleSubmit} className="space-y-4 mt-4">
            <p className="text-sm">Choose your own password to activate the account. Never use a password supplied by someone else.</p>
            <label className="block">Account password<input className="w-full" type="password" autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} required disabled={busy || expired} /></label>
            <label className="block">Confirm password<input className="w-full" type="password" autoComplete="new-password" value={confirmation} onChange={e => setConfirmation(e.target.value)} required disabled={busy || expired} /></label>
            <p className="text-sm">At least 15 characters; no more than 72 UTF-8 bytes. Your code will be checked when you activate the account.</p>
            <button type="submit" disabled={busy || expired || !validOTP(code) || !!validatePassword(password) || password !== confirmation} className="btn-primary w-full">{busy ? "Please wait…" : "Activate account"}</button>
            <button type="button" disabled={busy} onClick={back} className="text-primary">Back to code</button>
        </form>}
        {error && <div role="alert" className="error-text mt-4">{error}</div>}
        <button type="button" disabled={busy || remaining > 0} onClick={resend} className="mt-4 w-full text-primary disabled:opacity-50">{remaining > 0 ? `Request new code in ${remaining}s` : "Send a new code"}</button>
        <p className="mt-4 text-center"><Link to="/login?recover=1" className="text-primary">Recover access</Link></p>
        <p className="mt-4 text-center"><Link to="/login" className="text-primary">Return to login</Link></p>
    </div>;
}
