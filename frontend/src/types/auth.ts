export interface VerificationIssue {
    verificationId: string;
    expiresAt: string;
    resendAfter: string;
}

export interface RegisterRequest {
    username: string;
    email: string;
}

export interface RegisterResponse extends VerificationIssue {
    id: string;
    username: string;
    email: string;
    message: string;
    emailVerified: boolean;
    deliveryStatus: "pending";
}

export type LoginRequest = ({ identifier: string; username?: never } | { username: string; identifier?: never }) & { password: string };

export interface SessionResponse {
    token: string;
    accessExpiresAt: string;
    sessionExpiresAt: string;
}

export interface PasswordChangeProof {
    passwordChangeProof: string;
    expiresAt: string;
}

export interface PasswordChangeContinuation extends Partial<PasswordChangeProof> {
    requiresTwoFactor?: boolean;
    secondFactorMethod?: "email" | "totp" | "sms";
    challengeId?: string;
    requiresPasswordChange?: boolean;
}

export type SecondFactorResponse = Partial<SessionResponse> & PasswordChangeContinuation;

export interface LoginResponse extends PasswordChangeContinuation {
    token?: string;
    requiresTwoFactor: boolean;
    challengeId?: string;
    accessExpiresAt?: string;
    sessionExpiresAt?: string;
    id?: string;
    username?: string;
    email?: string;
}

export interface AuthErrorResponse {
    error?: string;
    message?: string;
    code?: string;
    verificationId?: string;
    expiresAt?: string;
    resendAfter?: string;
}
