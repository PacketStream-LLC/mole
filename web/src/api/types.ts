// Convenience aliases for the generated schema components.
//
// Importing these rather than re-deriving types from hook return values keeps the
// pages honest: they name the same schema the server publishes, so a field that is
// renamed or made optional upstream surfaces as a compile error here.
import type { components } from "./schema";

export type ClientInfo = components["schemas"]["ClientInfo"];
export type ServerInfo = components["schemas"]["ServerInfo"];
export type TunnelInfo = components["schemas"]["TunnelInfo"];
export type TunnelDetail = components["schemas"]["TunnelDetail"];
export type TokenInfo = components["schemas"]["TokenInfo"];
export type TowerInfo = components["schemas"]["TowerInfoResponse"];
export type UserInfo = components["schemas"]["UserInfo"];
