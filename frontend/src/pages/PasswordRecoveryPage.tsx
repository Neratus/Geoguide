import { useState } from "react";
import type { FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { forgotPassword, resetPassword } from "../api/auth";
import { authError, validOTP, validUUID, validatePassword } from "../utils/auth";
import { useAuthSubmit } from "../utils/useAuthSubmit";

type Step = "email" | "code" | "password";

export default function PasswordRecoveryPage() {
    const [email, setEmail] = useState("");
    const [step, setStep] = useState<Step>("email");
    const [verificationId, setVerificationId] = useState("");
    const [code, setCode] = useState("");
    const [password, setPassword] = useState("");
    const [confirm, setConfirm] = useState("");
    const { busy, error, setError, run } = useAuthSubmit();
    const navigate = useNavigate();
    const request = (e: FormEvent) => {
        e.preventDefault();
        void run(async () => {
            const { data } = await forgotPassword(email.trim().toLowerCase());
            if (!validUUID(data.verificationId)) throw new Error("Unable to start recovery. Please try again.");
            setVerificationId(data.verificationId);
            setCode("");
            setStep("code");
        }, "Unable to request recovery instructions");
    };
    const next = (e: FormEvent) => {
        e.preventDefault();
        if (busy) return;
        if (!validOTP(code)) { setError("Enter a six-digit code."); return; }
        setError("");
        setStep("password");
    };
    const back = () => {
        setError(""); setPassword(""); setConfirm(""); setStep("code");
    };
    const restart = () => {
        setError(""); setVerificationId(""); setCode(""); setPassword(""); setConfirm(""); setStep("email");
    };
    const reset = (e: FormEvent) => {
        e.preventDefault();
        void run(async () => {
            if (!validUUID(verificationId) || !validOTP(code)) throw new Error("Start recovery again and enter the six-digit code.");
            const problem = validatePassword(password);
            if (problem) throw new Error(problem);
            if (password !== confirm) throw new Error("Passwords do not match.");
            try {
                await resetPassword({ verificationId, code, newPassword: password });
            } catch (err) {
                if (["INVALID_VERIFICATION_CODE", "VERIFICATION_EXPIRED"].includes(authError(err).code ?? "")) {
                    setCode(""); setPassword(""); setConfirm(""); setStep("code");
                }
                throw err;
            }
            setVerificationId(""); setPassword(""); setConfirm(""); setCode("");
            navigate("/login", { replace: true });
        }, "Password reset failed");
    };
    return <div className="max-w-md mx-auto mt-10 p-6 border rounded shadow">
        <h1 className="text-heading text-center">{step === "password" ? "Set Password" : "Recover access"}</h1>
        <p className="text-sm text-center mt-2 mb-4">Step {step === "email" ? 1 : step === "code" ? 2 : 3} of 3</p>
        {step === "email" ? <form key="email" onSubmit={request} className="space-y-4">
            <label className="block">Email<input type="email" autoComplete="email" value={email} onChange={e => setEmail(e.target.value)} required disabled={busy} className="w-full" /></label>
            <button type="submit" disabled={busy} className="btn-primary w-full">Request code</button>
        </form> : step === "code" ? <form key="code" onSubmit={next} className="space-y-4">
            <p role="status" className="text-sm">If the account is eligible, recovery instructions will be sent. Enter the code from your latest recovery email.</p>
            <label className="block">Recovery code<input type="text" inputMode="numeric" autoComplete="one-time-code" maxLength={6} pattern="[0-9]{6}" value={code} onChange={e => setCode(e.target.value)} required disabled={busy} className="w-full text-center text-2xl" /></label>
            <button type="submit" disabled={busy || !validOTP(code)} className="btn-primary w-full">Continue</button>
            <button type="button" disabled={busy} onClick={restart} className="text-primary">Request another code</button>
            <p className="text-sm">If you need to start again, wait at least 60 seconds after your last request before requesting a new code. Earlier codes may no longer work.</p>
        </form> : <form key="password" onSubmit={reset} className="space-y-4">
            <label className="block">New password<input type="password" autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} required disabled={busy} className="w-full" /></label>
            <label className="block">Confirm password<input type="password" autoComplete="new-password" value={confirm} onChange={e => setConfirm(e.target.value)} required disabled={busy} className="w-full" /></label>
            <p className="text-sm">At least 15 characters; no more than 72 UTF-8 bytes. Your code will be checked when you reset the password.</p>
            <button type="submit" disabled={busy || !!validatePassword(password) || password !== confirm} className="btn-primary w-full">{busy ? "Please wait…" : "Reset password"}</button>
            <button type="button" disabled={busy} onClick={back} className="text-primary">Back to code</button>
        </form>}
        {error && <div role="alert" className="error-text mt-4">{error}</div>}
        <p className="mt-4 text-center"><Link to="/login" className="text-primary">Return to login</Link></p>
    </div>;
}
