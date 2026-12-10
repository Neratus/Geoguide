import { useRef, useState } from "react";
import { errorMessage } from "./auth";

export function useAuthSubmit() {
    const lock = useRef(false);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const run = async (action: () => Promise<void>, fallback: string) => {
        if (lock.current) return;
        lock.current = true;
        setBusy(true);
        setError("");
        try { await action(); }
        catch (err) { setError(errorMessage(err, fallback)); }
        finally { lock.current = false; setBusy(false); }
    };
    return { busy, error, setError, run };
}
