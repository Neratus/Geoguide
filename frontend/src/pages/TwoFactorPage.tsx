import { useState } from "react";
import type { FormEvent } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { useAuth } from "../contexts/AuthContext";
import { useAuthSubmit } from "../utils/useAuthSubmit";

export default function TwoFactorPage() {
    const [code, setCode] = useState("");
    const { busy, error, run } = useAuthSubmit();
    const { verifyTwoFactor } = useAuth();
    const location = useLocation();
    const navigate = useNavigate();
    const challengeId = typeof location.state?.challengeId === "string" ? location.state.challengeId : "";
    const method = location.state?.secondFactorMethod;
    const contactFactor = method === "email" || method === "sms";
    const handleSubmit = (e: FormEvent) => {
        e.preventDefault();
        void run(async () => {
            if (!challengeId || !code.trim()) throw new Error("Invalid challenge or code");
            const response = await verifyTwoFactor(challengeId, code.trim());
            setCode("");
            navigate(response.requiresPasswordChange ? "/password/change" : "/", { replace: true });
        }, "Invalid or expired code");
    };
    return <div className="max-w-md mx-auto mt-10 p-6 border rounded shadow">
        <h1 className="text-heading text-center">Two-Factor Authentication</h1>
        {challengeId ? <form onSubmit={handleSubmit} className="space-y-4">
            <label className="block">{method === "sms" ? "Code sent by SMS" : method === "email" ? "Code sent to your email" : "Authenticator code or backup code"}
                <input type="text" autoComplete="one-time-code" value={code} onChange={e => setCode(e.target.value)} maxLength={contactFactor ? 6 : 72} inputMode={contactFactor ? "numeric" : "text"} required disabled={busy} className="w-full text-center text-2xl" />
            </label>
            {error && <div role="alert" className="error-text">{error}</div>}
            <button type="submit" disabled={busy} className="btn-primary w-full">{busy ? "Verifying…" : "Verify"}</button>
        </form> : <p>Login challenge missing or expired. Sign in again.</p>}
        <p className="mt-4 text-center"><Link to="/login" className="text-primary">Return to login</Link></p>
    </div>;
}
