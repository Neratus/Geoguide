import apiClient from "./client";

export const generateReport = (data: { reportType: string; format: string; limit?: number; dateFrom?: string; dateTo?: string }) =>
    apiClient.post('/analytics/reports', data).then(res => res.data);