import { createContext, useContext, useEffect, useState, useCallback, useRef } from "react";
import type { ReactNode } from "react";
import { login, register, verifyTwoFactor, getProfile, logout } from "../api/auth";
import type { AuthProfile } from "../api/auth";
import { refreshSession, sessionSnapshot, subscribeSession } from "../api/session";
import type { LoginRequest, LoginResponse, RegisterRequest, RegisterResponse, SecondFactorResponse } from "../types/auth";
import { errorMessage } from "../utils/auth";

interface AuthContextType {
    user: AuthProfile | null;
    token: string | null;
    isLoading: boolean;
    authError: string | null;
    login: (data: LoginRequest) => Promise<LoginResponse>;
    register: (data: RegisterRequest) => Promise<RegisterResponse>;
    verifyTwoFactor: (challengeId: string, code: string) => Promise<SecondFactorResponse>;
    logout: () => Promise<void>;
    refreshProfile: () => Promise<void>;
    retrySession: () => Promise<void>;
}

const AuthContext = createContext<AuthContextType | undefined>(undefined);

export function AuthProvider({ children }: { children: ReactNode }) {
    const [session, setSession] = useState(sessionSnapshot);
    const [user, setUser] = useState<AuthProfile | null>(null);
    const [profileError, setProfileError] = useState<string | null>(null);
    const [loadingProfile, setLoadingProfile] = useState(false);
    const profileRevision = useRef(-1);
    const requestSequence = useRef(0);

    const refreshProfile = useCallback(async () => {
        const current = sessionSnapshot();
        if (!current.token) return;
        const request = ++requestSequence.current;
        setLoadingProfile(true);
        try {
            const { data } = await getProfile();
            if (request === requestSequence.current && sessionSnapshot().revision === current.revision) {
                profileRevision.current = current.revision;
                setUser(data);
                setProfileError(null);
            }
        } catch (error) {
            if (request === requestSequence.current && sessionSnapshot().revision === current.revision) setProfileError(errorMessage(error, "Unable to load profile. Try again."));
        } finally {
            if (request === requestSequence.current) setLoadingProfile(false);
        }
    }, []);

    useEffect(() => {
        const unsubscribe = subscribeSession(setSession);
        if (sessionSnapshot().status === "unknown") void refreshSession().catch(() => undefined);
        return unsubscribe;
    }, []);

    const hasToken = Boolean(session.token);
    useEffect(() => {
        ++requestSequence.current;
        profileRevision.current = -1;
        setUser(null);
        setProfileError(null);
        setLoadingProfile(false);
        if (hasToken) void refreshProfile();
    }, [hasToken, session.revision, refreshProfile]);

    const handleLogin = async (data: LoginRequest) => (await login(data)).data;
    const handleRegister = async (data: RegisterRequest) => (await register(data)).data;
    const handleVerifyTwoFactor = async (challengeId: string, code: string) => (await verifyTwoFactor({ challengeId, code })).data;
    const handleLogout = async () => { await logout(); };
    const retrySession = async () => {
        if (sessionSnapshot().token) await refreshProfile();
        else {
            const token = await refreshSession();
            if (!token && sessionSnapshot().error) throw new Error(sessionSnapshot().error ?? "Unable to restore session");
        }
    };

    const currentUser = profileRevision.current === session.revision && session.token ? user : null;
    return <AuthContext.Provider value={{
        user: currentUser, token: session.token,
        isLoading: session.status === "unknown" || (Boolean(session.token) && (loadingProfile || !currentUser) && !profileError),
        authError: session.error ?? profileError,
        login: handleLogin, register: handleRegister, verifyTwoFactor: handleVerifyTwoFactor,
        logout: handleLogout, refreshProfile, retrySession,
    }}>{children}</AuthContext.Provider>;
}

export function useAuth() {
    const context = useContext(AuthContext);
    if (!context) throw new Error("useAuth must be used within AuthProvider");
    return context;
}
