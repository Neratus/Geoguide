import { useState } from "react";
import type { FormEvent } from "react";
import { useNavigate, Link } from "react-router-dom";
import { useAuth } from "../contexts/AuthContext";
import { authError, verificationIssue } from "../utils/auth";
import { useAuthSubmit } from "../utils/useAuthSubmit";

export default function RegisterPage() {
    const [username, setUsername] = useState("");
    const [email, setEmail] = useState("");
    const { busy, error, run } = useAuthSubmit();
    const { register } = useAuth();
    const navigate = useNavigate();

    const handleSubmit = (e: FormEvent) => {
        e.preventDefault();
        void run(async () => {
            if (!username.trim() || /[@\s\x00-\x1f\x7f]/u.test(username.trim())) throw new Error("Username cannot contain spaces, @ or control characters.");
            let result;
            try {
                result = await register({ username: username.trim(), email: email.trim().toLowerCase() });
            } catch (err) {
                if (authError(err).code === "ACCOUNT_CONFLICT") throw new Error("Username or email is already in use. If you have an account or started registration earlier, recover access below.");
                throw err;
            }
            const issue = verificationIssue(result);
            if (!issue) throw new Error("Account created, but verification could not start. Recover access using your email.");
            navigate("/verify", { state: issue, replace: true });
        }, "Registration failed");
    };

    return <div className="max-w-md mx-auto mt-10 p-6 border rounded shadow">
        <h1 className="text-heading text-center">Register</h1>
        <p className="text-sm text-center mt-2 mb-4">Step 1 of 3</p>
        <form onSubmit={handleSubmit} className="space-y-4">
            <label className="block">Username<input type="text" autoComplete="username" value={username} onChange={e => setUsername(e.target.value)} maxLength={100} required disabled={busy} className="w-full" /></label>
            <label className="block">Email<input type="email" autoComplete="email" value={email} onChange={e => setEmail(e.target.value)} maxLength={254} required disabled={busy} className="w-full" /></label>
            <p className="text-sm">We will email you a code. You will set your password after entering the code.</p>
            {error && <div role="alert" className="error-text">{error}</div>}
            <button type="submit" className="btn-primary w-full" disabled={busy}>{busy ? "Registering…" : "Register"}</button>
        </form>
        <p className="mt-4 text-center"><Link to="/login?recover=1" className="text-primary">Already started registration? Recover access</Link></p>
        <p className="mt-4 text-center">Already have an account? <Link to="/login" className="text-primary">Login</Link></p>
    </div>;
}
