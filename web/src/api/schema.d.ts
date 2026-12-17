// Code generated from the tower's OpenAPI document. DO NOT EDIT.
// Regenerate with: npm run gen:api

export interface paths {
    "/v1/auth/methods": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Describe how to authenticate with this tower */
        get: operations["auth-methods"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/auth/signin": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Exchange a username and password for a bearer token */
        post: operations["auth-signin"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/auth/signout": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Revoke the calling credential */
        post: operations["auth-signout"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/client-auth/methods": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Describe how a mole client signs in to this tower */
        get: operations["client-auth-methods"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/clients": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List clients the caller can see */
        get: operations["list-clients"];
        put?: never;
        /** Register a client and receive its tunnel assignment */
        post: operations["register-client"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/clients/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        /** Delete a client and the tunnels it exports */
        delete: operations["delete-client"];
        options?: never;
        head?: never;
        /** Rename a client */
        patch: operations["update-client"];
        trace?: never;
    };
    "/v1/info": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Describe this tower and the calling principal */
        get: operations["get-tower-info"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/servers": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List servers the caller can see */
        get: operations["list-servers"];
        put?: never;
        /** Register a server */
        post: operations["register-server"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/servers/discover": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Discover connected servers an agent can attach to */
        get: operations["discover-servers"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/servers/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        /** Delete a server */
        delete: operations["delete-server"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/servers/{id}/maintenance": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /** Put a server in or out of maintenance, evicting the clients attached to it */
        put: operations["set-server-maintenance"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/tokens": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List agent tokens (values are never returned) */
        get: operations["list-tokens"];
        put?: never;
        /** Mint an agent token and return it once */
        post: operations["create-token"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/tokens/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        /** Revoke an agent token */
        delete: operations["revoke-token"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/traffic": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Query traffic the caller can see
         * @description Sums the bytes that crossed tunnels, over a time range, optionally bucketed by step and grouped by tunnel, consumer, server, owner, session, leg, type or rating. A caller sees traffic of tunnels its owner exports and of sessions its owner consumed; an admin sees all. Relayed traffic is counted by the servers that carried it. Peer-to-peer traffic crosses no server: it is what the exporting client reported, unverified, and a client may be set not to report it. Ask for type=relayed and rating=standard for anything that is billed.
         */
        get: operations["query-traffic"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/tunnels": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List tunnels reachable by the caller */
        get: operations["list-tunnels"];
        put?: never;
        /** Define a tunnel on a client */
        post: operations["create-tunnel"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/tunnels/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Get a single tunnel the caller can reach */
        get: operations["get-tunnel"];
        put?: never;
        post?: never;
        /** Delete a tunnel */
        delete: operations["delete-tunnel"];
        options?: never;
        head?: never;
        /** Edit a tunnel's name, target or mode */
        patch: operations["update-tunnel"];
        trace?: never;
    };
    "/v1/tunnels/{id}/config": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Read a tunnel's configuration, including its target */
        get: operations["get-tunnel-config"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/tunnels/{id}/ownership": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Check whether a tunnel belongs to an owner (admin only) */
        get: operations["check-tunnel-ownership"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/users": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List local accounts */
        get: operations["list-users"];
        put?: never;
        /** Create a local account */
        post: operations["create-user"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/users/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        /** Delete a local account */
        delete: operations["delete-user"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/users/{id}/admin": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /** Grant or revoke admin on a local account */
        put: operations["set-user-admin"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/users/{id}/password": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /** Replace a local account's password and end its sessions */
        put: operations["set-user-password"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/v1/zero-ratings": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** List who is exempt from relay billing (admin) */
        get: operations["list-zero-ratings"];
        /**
         * Exempt a client, server or user from relay billing (admin)
         * @description Relayed sessions brokered from now on that involve it are neither counted against the tunnel owner's relay quota nor refused when that quota is used up. A client covers what it consumes and exports; a server what it carries and consumes; a user every agent signed in with that account, consuming or exporting. Sessions already open keep their rating. Setting it again replaces the note.
         */
        put: operations["set-zero-rating"];
        post?: never;
        /** Bill relayed traffic of a client, server or user again (admin) */
        delete: operations["delete-zero-rating"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
}
export type webhooks = Record<string, never>;
export interface components {
    schemas: {
        AuthMethod: {
            client_id?: string;
            issuer?: string;
            kind: string;
            request_inputs?: components["schemas"]["AuthRequestInput"][] | null;
            scopes?: string[] | null;
        };
        AuthMethodsResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/AuthMethodsResponse.json
             */
            readonly $schema?: string;
            methods: components["schemas"]["AuthMethod"][] | null;
            provider: string;
            token_exchange_path?: string;
        };
        AuthRequestInput: {
            choices_path?: string;
            description?: string;
            empty_label?: string;
            header: string;
            label: string;
            name?: string;
            placeholder?: string;
            required?: boolean;
        };
        ClientInfo: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ClientInfo.json
             */
            readonly $schema?: string;
            connected: boolean;
            created_at: string;
            datagrams?: boolean;
            ephemeral?: boolean;
            expires_at?: string;
            id: string;
            name: string;
            owner_id?: string;
            renamed?: boolean;
            reported_name?: string;
            server_id?: string;
            /** Format: int64 */
            tunnel_count: number;
            updated_at: string;
            user_id?: string;
            zero_rated?: boolean;
        };
        CreateTokenRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/CreateTokenRequest.json
             */
            readonly $schema?: string;
            admin?: boolean;
            label?: string;
            owner_id?: string;
            user_id?: string;
        };
        CreateTokenResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/CreateTokenResponse.json
             */
            readonly $schema?: string;
            token: components["schemas"]["TokenInfo"];
            value: string;
        };
        CreateTunnelRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/CreateTunnelRequest.json
             */
            readonly $schema?: string;
            client_id: string;
            direct_only?: boolean;
            mode?: string;
            name: string;
            /** @enum {string} */
            protocol?: "" | "tcp" | "udp";
            /** @enum {string} */
            proxy_protocol?: "" | "v1" | "v2";
            target: string;
        };
        CreateUserRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/CreateUserRequest.json
             */
            readonly $schema?: string;
            admin?: boolean;
            password: string;
            username: string;
        };
        DiscoverServersResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/DiscoverServersResponse.json
             */
            readonly $schema?: string;
            servers: components["schemas"]["DiscoveredServer"][] | null;
        };
        DiscoveredServer: {
            endpoints: components["schemas"]["Endpoint"][] | null;
            id: string;
        };
        Endpoint: {
            address: string;
            audience?: string;
            transport: string;
        };
        ErrorDetail: {
            /** @description Where the error occurred, e.g. 'body.items[3].tags' or 'path.thing-id' */
            location?: string;
            /** @description Error message text */
            message?: string;
            /** @description The value at the given location */
            value?: unknown;
        };
        ErrorModel: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ErrorModel.json
             */
            readonly $schema?: string;
            /**
             * @description A human-readable explanation specific to this occurrence of the problem.
             * @example Property foo is required but is missing.
             */
            detail?: string;
            /** @description Optional list of individual error details */
            errors?: components["schemas"]["ErrorDetail"][] | null;
            /**
             * Format: uri
             * @description A URI reference that identifies the specific occurrence of the problem.
             * @example https://example.com/error-log/abc123
             */
            instance?: string;
            /**
             * Format: int64
             * @description HTTP status code
             * @example 400
             */
            status?: number;
            /**
             * @description A short, human-readable summary of the problem type. This value should not change between occurrences of the error.
             * @example Bad Request
             */
            title?: string;
            /**
             * Format: uri
             * @description A URI reference to human-readable documentation for the error.
             * @default about:blank
             * @example https://example.com/errors/example
             */
            type: string;
        };
        Lease: {
            expires_at: string;
            /** Format: double */
            renew_after_seconds: number;
        };
        ListClientsResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ListClientsResponse.json
             */
            readonly $schema?: string;
            clients: components["schemas"]["ClientInfo"][] | null;
        };
        ListServersResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ListServersResponse.json
             */
            readonly $schema?: string;
            servers: components["schemas"]["ServerInfo"][] | null;
        };
        ListTokensResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ListTokensResponse.json
             */
            readonly $schema?: string;
            tokens: components["schemas"]["TokenInfo"][] | null;
        };
        ListTunnelsResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ListTunnelsResponse.json
             */
            readonly $schema?: string;
            tunnels: components["schemas"]["TunnelInfo"][] | null;
        };
        ListUsersResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ListUsersResponse.json
             */
            readonly $schema?: string;
            users: components["schemas"]["UserInfo"][] | null;
        };
        ListZeroRatingsResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ListZeroRatingsResponse.json
             */
            readonly $schema?: string;
            zero_ratings: components["schemas"]["ZeroRatingInfo"][] | null;
        };
        PrincipalProfile: {
            display_name?: string;
            email?: string;
            picture_url?: string;
            username?: string;
        };
        RegisterClientRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/RegisterClientRequest.json
             */
            readonly $schema?: string;
            ephemeral?: boolean;
            id?: string;
            name: string;
        };
        RegisterClientResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/RegisterClientResponse.json
             */
            readonly $schema?: string;
            id: string;
            lease?: components["schemas"]["Lease"];
            rpc_ticket?: string;
            tunnels: components["schemas"]["TunnelAssignment"][] | null;
        };
        RegisterServerRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/RegisterServerRequest.json
             */
            readonly $schema?: string;
            ephemeral?: boolean;
            id?: string;
            name: string;
        };
        RegisterServerResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/RegisterServerResponse.json
             */
            readonly $schema?: string;
            id: string;
        };
        ServerInfo: {
            allow_ingress: boolean;
            /** Format: int64 */
            clients: number;
            connected: boolean;
            created_at: string;
            draining?: boolean;
            endpoints?: components["schemas"]["Endpoint"][] | null;
            ephemeral?: boolean;
            id: string;
            maintenance: boolean;
            name: string;
            owner_id?: string;
            peer_url?: string;
            public: boolean;
            updated_at: string;
            zero_rated?: boolean;
        };
        ServerMaintenanceResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ServerMaintenanceResponse.json
             */
            readonly $schema?: string;
            /** Format: int64 */
            evicted_clients: number;
            maintenance: boolean;
            server_id: string;
        };
        SetServerMaintenanceRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/SetServerMaintenanceRequest.json
             */
            readonly $schema?: string;
            maintenance: boolean;
        };
        SetUserAdminRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/SetUserAdminRequest.json
             */
            readonly $schema?: string;
            admin: boolean;
        };
        SetUserPasswordRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/SetUserPasswordRequest.json
             */
            readonly $schema?: string;
            password: string;
        };
        SetZeroRatingRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/SetZeroRatingRequest.json
             */
            readonly $schema?: string;
            /** @description The client or server id, or the user id the auth provider gives the account */
            id: string;
            /** @enum {string} */
            kind: "client" | "server" | "user";
            /** @description Why, for whoever reads the list later */
            note?: string;
        };
        SignInRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/SignInRequest.json
             */
            readonly $schema?: string;
            password: string;
            username: string;
        };
        SignInResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/SignInResponse.json
             */
            readonly $schema?: string;
            /** Format: int64 */
            expires_in: number;
            token: string;
        };
        TokenInfo: {
            admin: boolean;
            created_at: string;
            id: string;
            label?: string;
            owner_id?: string;
            self?: boolean;
            user_id?: string;
        };
        TowerInfoResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/TowerInfoResponse.json
             */
            readonly $schema?: string;
            account_admin: boolean;
            admin: boolean;
            available_providers: string[] | null;
            console_url: string | null;
            external_url?: string;
            owner_id?: string;
            profile?: components["schemas"]["PrincipalProfile"];
            provider: string;
            token_admin: boolean;
            token_management: boolean;
            user_id?: string;
            user_management: boolean;
        };
        TrafficResponse: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/TrafficResponse.json
             */
            readonly $schema?: string;
            from: string;
            group_by: string[] | null;
            rows: components["schemas"]["TrafficRow"][] | null;
            step?: string;
            to: string;
            /** @description What was counted: relayed, p2p or combined */
            type: string;
        };
        TrafficRow: {
            /** @description Start of the time bucket, RFC 3339 */
            bucket?: string;
            /**
             * Format: int64
             * @description Bytes from the exporter to the consumer
             */
            bytes_down: number;
            /**
             * Format: int64
             * @description Bytes from the consumer to the exporter
             */
            bytes_up: number;
            consumer_id?: string;
            deny_reason?: string;
            /** @description The server address the consumer reached */
            dst_ip?: string;
            leg?: string;
            owner_id?: string;
            /** @description tcp, or udp for WebRTC */
            protocol?: string;
            /** @description zero: relayed traffic an admin exempted from billing. standard: all the rest */
            rating?: string;
            server_id?: string;
            session_id?: string;
            /** @description Where the consumer connected from */
            src_ip?: string;
            /**
             * Format: int64
             * @description Consumer streams a server refused
             */
            streams_denied: number;
            /** Format: int64 */
            streams_opened: number;
            tunnel_id?: string;
            /** @description relayed: counted by a server. p2p: claimed by the exporting client, unverified */
            type?: string;
        };
        TunnelAssignment: {
            id: string;
            mode: string;
            name: string;
            protocol?: string;
            proxy_protocol?: string;
            target: string;
        };
        TunnelDetail: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/TunnelDetail.json
             */
            readonly $schema?: string;
            client_id: string;
            direct_only?: boolean;
            id: string;
            mode: string;
            name: string;
            protocol?: string;
            proxy_protocol?: string;
            target: string;
        };
        TunnelInfo: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/TunnelInfo.json
             */
            readonly $schema?: string;
            client_id: string;
            direct_only?: boolean;
            id: string;
            mode: string;
            name: string;
            protocol?: string;
        };
        TunnelOwnership: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/TunnelOwnership.json
             */
            readonly $schema?: string;
            mode: string;
            name: string;
            owned: boolean;
            owner_id: string;
            tunnel_id: string;
        };
        UpdateClientRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/UpdateClientRequest.json
             */
            readonly $schema?: string;
            name?: string;
        };
        UpdateTunnelRequest: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/UpdateTunnelRequest.json
             */
            readonly $schema?: string;
            direct_only?: boolean;
            mode?: string;
            name?: string;
            /** @enum {string} */
            proxy_protocol?: "" | "v1" | "v2";
            target?: string;
        };
        UserInfo: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/UserInfo.json
             */
            readonly $schema?: string;
            admin: boolean;
            created_at: string;
            id: string;
            updated_at: string;
            username: string;
        };
        ZeroRatingInfo: {
            /**
             * Format: uri
             * @description A URL to the JSON Schema for this object.
             * @example https://example.com/schemas/ZeroRatingInfo.json
             */
            readonly $schema?: string;
            created_at: string;
            created_by?: string;
            id: string;
            kind: string;
            name?: string;
            note?: string;
        };
    };
    responses: never;
    parameters: never;
    requestBodies: never;
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export interface operations {
    "auth-methods": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["AuthMethodsResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "auth-signin": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SignInRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SignInResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "auth-signout": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "client-auth-methods": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["AuthMethodsResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "list-clients": {
        parameters: {
            query?: {
                /** @description Optional name filter */
                q?: string;
                /** @description Only clients belonging to this owner (project) */
                owner_id?: string;
                /** @description Maximum results (0 = no limit) */
                limit?: number;
                /** @description Results to skip */
                offset?: number;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ListClientsResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "register-client": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["RegisterClientRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["RegisterClientResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "delete-client": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Resource id */
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "update-client": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Client id */
                id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["UpdateClientRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ClientInfo"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "get-tower-info": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TowerInfoResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "list-servers": {
        parameters: {
            query?: {
                /** @description Optional name filter */
                q?: string;
                /** @description Maximum results (0 = no limit) */
                limit?: number;
                /** @description Results to skip */
                offset?: number;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ListServersResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "register-server": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["RegisterServerRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["RegisterServerResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "discover-servers": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["DiscoverServersResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "delete-server": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Resource id */
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "set-server-maintenance": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Server id */
                id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SetServerMaintenanceRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ServerMaintenanceResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "list-tokens": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ListTokensResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "create-token": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateTokenRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["CreateTokenResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "revoke-token": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Token id */
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "query-traffic": {
        parameters: {
            query?: {
                /** @description Start of the range, RFC 3339 (default: 24h before to) */
                from?: string;
                /** @description End of the range, RFC 3339, exclusive (default: now) */
                to?: string;
                /** @description Bucket width, e.g. 1m, 1h, 24h; whole minutes. Empty totals the range */
                step?: string;
                /** @description Comma-separated: tunnel, consumer, server, owner, session, leg, type, rating, src_ip, dst_ip, protocol, deny_reason */
                group_by?: string;
                /** @description Which traffic to count. "relayed" is what servers carried and the only traffic that can be billed; "p2p" is what exporting clients say they served peer to peer; "combined" is both */
                type?: "relayed" | "p2p" | "combined";
                /** @description Only traffic of this rating. "zero" is relayed traffic an admin exempted from billing; "standard" is all the rest. Empty counts both */
                rating?: "standard" | "zero";
                tunnel_id?: string;
                /** @description The consuming client or server */
                consumer_id?: string;
                server_id?: string;
                session_id?: string;
                /** @description Only tunnels exported by this owner */
                owner_id?: string;
                /** @description Only consumers connecting from this address */
                src_ip?: string;
                /** @description Only consumers reaching this server address */
                dst_ip?: string;
                /** @description Which client segment to count. "consumer" or "exporter" counts every session once, from that side; "all" counts what each server carried, so a session meshed across two servers counts twice */
                leg?: "consumer" | "exporter" | "all";
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TrafficResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "list-tunnels": {
        parameters: {
            query?: {
                /** @description Optional name filter */
                q?: string;
                /** @description Only tunnels exported by clients belonging to this owner (project) */
                owner_id?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ListTunnelsResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "create-tunnel": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateTunnelRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TunnelDetail"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "get-tunnel": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Tunnel id */
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TunnelInfo"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "delete-tunnel": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Resource id */
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "update-tunnel": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Tunnel id */
                id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["UpdateTunnelRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TunnelDetail"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "get-tunnel-config": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description Tunnel id */
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TunnelDetail"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "check-tunnel-ownership": {
        parameters: {
            query: {
                /** @description Owner (project) to check the tunnel against */
                owner_id: string;
            };
            header?: never;
            path: {
                /** @description Tunnel id */
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TunnelOwnership"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "list-users": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ListUsersResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "create-user": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["CreateUserRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["UserInfo"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "delete-user": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description User id */
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "set-user-admin": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description User id */
                id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SetUserAdminRequest"];
            };
        };
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "set-user-password": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description User id */
                id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SetUserPasswordRequest"];
            };
        };
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "list-zero-ratings": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ListZeroRatingsResponse"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "set-zero-rating": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SetZeroRatingRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ZeroRatingInfo"];
                };
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
    "delete-zero-rating": {
        parameters: {
            query: {
                kind: "client" | "server" | "user";
                /** @description The client, server or user id */
                id: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["ErrorModel"];
                };
            };
        };
    };
}
