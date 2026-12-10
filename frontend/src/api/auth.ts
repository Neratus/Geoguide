import apiClient from "./client";
import { authHTTP, completeSecondFactor, endSession, loginSession } from "./session";
import type { RegisterRequest, RegisterResponse, VerificationIssue } from "../types/auth";
import type { ProfileResponse, UserResponse } from "../types/api";

export type AuthProfile = ProfileResponse & { emailVerified?: boolean; phoneVerified?: boolean; twoFactorEnabled?: boolean };

export const register = (data: RegisterRequest) => authHTTP.post<RegisterResponse>("/auth/register", data);
export const login = loginSession;
export const verifyTwoFactor = completeSecondFactor;
export const logout = endSession;
export const getProfile = () => apiClient.get<AuthProfile>("/auth/profile");
export const updateProfile = (data: Partial<ProfileResponse>) => apiClient.patch<AuthProfile>("/auth/profile", data);
export const verifyContact = (data: { verificationId: string; code: string; newPassword: string }) => authHTTP.post("/auth/verify", data);
export const resendVerification = (verificationId: string) => authHTTP.post<VerificationIssue & { deliveryStatus: "pending" }>("/auth/verify/resend", { verificationId });
export const forgotPassword = (email: string) => authHTTP.post<{ verificationId: string; message: string }>("/auth/password/forgot", { email });
export const resetPassword = (data: { verificationId: string; code: string; newPassword: string }) => authHTTP.post<{ message: string }>("/auth/password/reset", data);
export { startPhoneVerification, finishPhoneVerification } from "./session";
export const getUsers = (params?: { limit?: number; offset?: number; search?: string }) => apiClient.get<UserResponse[]>("/moderation/users", { params }).then(res => res.data);
export const moderateUser = (userId: string, data: { block: boolean; reason?: string }) => apiClient.post("/moderation/users", { userId, ...data });
