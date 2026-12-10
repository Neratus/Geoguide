import axios from "axios";
import type { AuthErrorResponse, VerificationIssue } from "../types/auth";

export function authError(error: unknown): AuthErrorResponse {
    return axios.isAxiosError<AuthErrorResponse>(error) ? error.response?.data ?? {} : {};
}

export function errorMessage(error: unknown, fallback: string): string {
    const data = authError(error);
    if (data.code === "RATE_LIMITED") return "Too many attempts. Please try again later.";
    if (data.code === "TOTP_ENROLLMENT_REQUIRED") return "Your role requires TOTP. Contact the operator for secure initial enrollment.";
    if (data.code === "AUTH_UNAVAILABLE") return "Authentication is temporarily unavailable.";
    if (data.code === "VERIFICATION_COOLDOWN") return "Please wait before requesting another code.";
    return data.error || data.message || (error instanceof Error && !axios.isAxiosError(error) ? error.message : fallback);
}

export function validUUID(value: string) {
    return /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value) && value !== "00000000-0000-0000-0000-000000000000";
}

export function verificationIssue(value: unknown): VerificationIssue | null {
    if (!value || typeof value !== "object") return null;
    const issue = value as Partial<VerificationIssue>;
    if (typeof issue.verificationId !== "string" || !validUUID(issue.verificationId) || typeof issue.expiresAt !== "string" || !Number.isFinite(Date.parse(issue.expiresAt)) || typeof issue.resendAfter !== "string" || !Number.isFinite(Date.parse(issue.resendAfter))) return null;
    return { verificationId: issue.verificationId, expiresAt: issue.expiresAt, resendAfter: issue.resendAfter };
}

export function validatePassword(password: string): string | null {
    if (Array.from(password).length < 15) return "Password must be at least 15 characters.";
    if (new TextEncoder().encode(password).length > 72) return "Password must not exceed 72 UTF-8 bytes.";
    return null;
}

export const validOTP = (code: string) => /^[0-9]{6}$/.test(code);
