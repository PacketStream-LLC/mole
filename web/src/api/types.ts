// Aliases for the generated schema components, so a field renamed or made optional
// upstream is a compile error here.
import type { components } from "./schema";

export type ClientInfo = components["schemas"]["ClientInfo"];
export type ServerInfo = components["schemas"]["ServerInfo"];
export type TunnelInfo = components["schemas"]["TunnelInfo"];
export type TunnelDetail = components["schemas"]["TunnelDetail"];
export type TokenInfo = components["schemas"]["TokenInfo"];
export type TowerInfo = components["schemas"]["TowerInfoResponse"];
export type ZeroRatingInfo = components["schemas"]["ZeroRatingInfo"];
export type UserInfo = components["schemas"]["UserInfo"];
