import { useState } from "react";
import type { FormEvent } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useAuth } from "../contexts/AuthContext";
import { authError, verificationIssue } from "../utils/auth";
import { useAuthSubmit } from "../utils/useAuthSubmit";
import PasswordRecoveryPage from "./PasswordRecoveryPage";

export default function LoginPage() {
    const [params] = useSearchParams();
    return params.get("recover") === "1" ? <PasswordRecoveryPage /> : <LoginForm />;
}

function LoginForm() {
    const [identifier, setIdentifier] = useState("");
    const [password, setPassword] = useState("");
    const { busy, error, run } = useAuthSubmit();
    const { login, authError: sessionError, retrySession } = useAuth();
    const navigate = useNavigate();

    const handleSubmit = (e: FormEvent) => {
        e.preventDefault();
        void run(async () => {
            try {
                const response = await login({ identifier: identifier.trim(), password });
                setPassword("");
                if (response.requiresPasswordChange) {
                    navigate("/password/change", { replace: true });
                } else if (response.requiresTwoFactor && response.challengeId) {
                    navigate("/2fa/verify", { state: { challengeId: response.challengeId, secondFactorMethod: response.secondFactorMethod } });
                } else if (response.token) navigate("/", { replace: true });
                else throw new Error("Invalid login response");
            } catch (err) {
                const data = authError(err);
                const issue = verificationIssue(data);
                if (data.code === "EMAIL_NOT_VERIFIED" && issue) {
                    setPassword("");
                    navigate("/verify", { state: issue });
                    return;
                }
                throw err;
            }
        }, "Login failed");
    };

    return <div className="max-w-md mx-auto mt-10 p-6 border rounded shadow">
        <h1 className="text-heading text-center">Login</h1>
        <form onSubmit={handleSubmit} className="space-y-4">
            <label className="block">Email or username
                <input type="text" autoComplete="username" value={identifier} onChange={e => setIdentifier(e.target.value)} required disabled={busy} className="w-full" />
            </label>
            <label className="block">Password
                <input type="password" autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} required disabled={busy} className="w-full" />
            </label>
            {(error || sessionError) && <div role="alert" className="error-text">{error || sessionError}</div>}
            <button type="submit" disabled={busy} className="btn-primary w-full">{busy ? "Signing in…" : "Login"}</button>
        </form>
        {sessionError && <button type="button" disabled={busy} className="mt-3 text-primary" onClick={() => void run(async () => { await retrySession(); }, "Unable to restore session")}>Restore session</button>}
        <p className="mt-4 text-center"><Link to="/login?recover=1" className="text-primary">Forgot password or need to finish registration?</Link></p>
        <p className="mt-4 text-center">Don't have an account? <Link to="/register" className="text-primary">Register</Link></p>
    </div>;
}
