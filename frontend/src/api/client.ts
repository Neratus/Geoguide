import axios from "axios";
import { apiBase } from "../utils/deployment";
import { accessForRequest, refreshSession, sessionSnapshot } from "./session";

const apiClient = axios.create({ baseURL: apiBase, withCredentials: true, timeout: 20000 });

apiClient.interceptors.request.use(async config => {
    if (/^(?:[a-z][a-z0-9+.-]*:|\/\/)/i.test(config.url ?? "")) throw new Error("Only relative API URLs are allowed.");
    const initial = sessionSnapshot();
    const previousRevision = (config as typeof config & { _geoguideRevision?: number })._geoguideRevision;
    if (previousRevision !== undefined && previousRevision !== initial.revision) throw new Error("Session changed. Please retry.");
    const token = await accessForRequest();
    const current = sessionSnapshot();
    if (token !== current.token || initial.revision !== current.revision) throw new Error("Session changed. Please retry.");
    Object.assign(config, { _geoguideRevision: current.revision });
    if (token) config.headers.Authorization = `Bearer ${token}`;
    else delete config.headers.Authorization;
    return config;
});

apiClient.interceptors.response.use(response => {
    const revision = (response.config as typeof response.config & { _geoguideRevision?: number })._geoguideRevision;
    if (revision !== undefined && revision !== sessionSnapshot().revision) throw new Error("Session changed. Please retry.");
    return response;
}, async error => {
    const config = error.config;
    // Replay only reads, once. Never automatically repeat a mutation.
    if (error.response?.status !== 401 || !config || config._geoguideRetried || !config.headers?.Authorization || !["get", "head"].includes((config.method ?? "get").toLowerCase())) throw error;
    const before = sessionSnapshot();
    if (!before.token || config._geoguideRevision !== before.revision) throw error;
    config._geoguideRetried = true;
    const sent = String(config.headers.Authorization);
    const token = sent === `Bearer ${before.token}` ? await refreshSession() : before.token;
    if (!token || sessionSnapshot().revision !== before.revision) throw error;
    return apiClient.request(config);
});

export default apiClient;
