import AppKit
import Observation
import SwiftUI

/// The mole CLI inside the app, and the daemon it runs. Everything mole does stays in the CLI:
/// this starts it, answers what it asks, and reads what it prints.
@MainActor @Observable final class Mole {
    static let shared = Mole()

    /// What `mole tunnel list --json` and `mole list --json` print; `client_id` is this Mac's, empty until the daemon has registered.
    struct TunnelList: Decodable {
        struct Row: Decodable, Identifiable {
            let id, name, client_id, mode: String
            var client_name, target, proxy_protocol: String?
            /// Whether its machine is on the tower now; not said where this sign-in may not list machines.
            var client_connected: Bool?
            /// Only said when on: a direct tunnel that is refused rather than relayed.
            var direct_only: Bool?
            /// "udp" for a tunnel that carries datagrams; not said for TCP.
            var `protocol`: String?
            var udp: Bool { self.protocol == "udp" }
        }

        var client_id = ""
        var tunnels: [Row] = []
    }

    /// What `mole traffic --json` counted, summed.
    struct Traffic: Decodable {
        struct Row: Decodable {
            let bytes_up, bytes_down, streams_opened: UInt64
            let bucket: String?
            /// `relayed` or `p2p` when grouped by it; a tower from before peer-to-peer was counted says nothing, and counted only relayed.
            var type: String?
            var at: Date? { bucket.flatMap { try? Date($0, strategy: .iso8601) } }
            var path: String { type == "p2p" ? "Peer-to-peer" : "Relayed" }
        }
        let rows: [Row]
        var up: UInt64 { rows.reduce(0) { $0 + $1.bytes_up } }
        var down: UInt64 { rows.reduce(0) { $0 + $1.bytes_down } }
        var streams: UInt64 { rows.reduce(0) { $0 + $1.streams_opened } }
    }
    private(set) var traffic: Traffic?

    /// What the daemon itself served since it started: the tower never sees the peer-to-peer part.
    struct Served: Decodable {
        struct Path: Decodable { let bytes_up, bytes_down, streams_opened: UInt64; let streams_open: Int }
        let relayed, direct: Path
    }
    private(set) var served: Served?

    /// One reading of what flowed in the two seconds before it, for the dashboard's graphs.
    struct Sample: Identifiable {
        let id: Int
        let at: Date
        let up, down: Double
        let direct, relayed: Int
    }
    private(set) var samples: [Sample] = []
    private var sampled: Served?
    private var sampler: Task<Void, Never>?

    private func sample() {
        let total = { (s: Served?) in ((s?.direct.bytes_up ?? 0) + (s?.relayed.bytes_up ?? 0), (s?.direct.bytes_down ?? 0) + (s?.relayed.bytes_down ?? 0)) }
        let (a, b) = (total(sampled), total(served))
        // A restarted daemon counts from nothing again: that is no traffic, not a negative one.
        let rate = { (new: UInt64, old: UInt64) in new >= old ? Double(new - old) / 2 : 0 }
        let next = Sample(id: (samples.last?.id ?? 0) + 1, at: .now, up: rate(b.0, a.0), down: rate(b.1, a.1), direct: served?.direct.streams_open ?? 0, relayed: served?.relayed.streams_open ?? 0)
        samples = Array((samples + [next]).suffix(150))
        sampled = served
    }
    private(set) var trafficError = ""

    enum Daemon: Equatable {
        case stopped, running
        /// It ended on its own, with its last line; it is started again shortly.
        case failed(String)
    }

    /// What `mole login --ask-json` asks: a username, a password, or something the tower wants at sign-in.
    struct Question: Decodable, Equatable {
        struct Choice: Decodable, Hashable {
            let value: String
            var label: String?
        }

        let ask, label: String
        var description: String?
        var secret: Bool?
        var choices: [Choice]?
    }

    /// What `mole whoami --json` says.
    struct Identity: Decodable {
        let tower: String
        var name, username, console: String?
        /// What was chosen at sign-in, by name: "project".
        var inputs: [String: String]?
    }

    /// Who is signed in, or nil when signed out.
    private(set) var identity: Identity?
    /// This Mac's tunnels with their targets, and every tunnel it reaches on the tower; nil until they have been read.
    private(set) var mine: TunnelList?
    private(set) var reachable: TunnelList?
    /// Another machine's tunnels by its client id, as `mole tunnel list --json --client` gives them:
    /// with their targets where this sign-in may manage them.
    private(set) var theirs: [String: TunnelList] = [:]
    /// Why the tunnels could not be listed; the last lists stand meanwhile.
    private(set) var tunnelsError = ""
    /// Why the tower could not be asked who is signed in; the last answer stands meanwhile.
    private(set) var unreachable = ""
    private(set) var daemon = Daemon.stopped
    /// A line the daemon said, numbered so that it stays the same line as older ones are dropped.
    struct Line: Identifiable {
        let id: Int
        let text: String
    }

    /// The daemon's output, newest last.
    private(set) var logs: [Line] = []

    /// A sign-in under way, what it waits to be told, and why the last one ended.
    private(set) var signingIn = false
    private(set) var question: Question?
    private(set) var signInError = ""
    /// Counts sign-ins that worked, for what waits on one.
    private(set) var signIns = 0

    /// The tower to sign in to, as typed. Kept across launches; an installer may set it.
    var tower: String = UserDefaults.standard.string(forKey: "tower") ?? "" {
        didSet { UserDefaults.standard.set(tower, forKey: "tower") }
    }

    /// Whether the daemon should run while signed in. Kept across launches.
    var serving: Bool = UserDefaults.standard.object(forKey: "serving") as? Bool ?? true {
        didSet {
            UserDefaults.standard.set(serving, forKey: "serving")
            reconcile()
        }
    }

    /// Whether the daemon tells the tower what it served peer to peer. Kept across launches.
    var reporting: Bool = UserDefaults.standard.object(forKey: "reporting") as? Bool ?? true {
        didSet {
            UserDefaults.standard.set(reporting, forKey: "reporting")
            guard reporting != oldValue, let ending = process else { return }
            stop()
            // The daemon reads it once, as it starts; the old one leaves the tower before the next takes its place.
            restarting += 1
            DispatchQueue.global().async {
                ending.waitUntilExit()
                DispatchQueue.main.async {
                    MainActor.assumeIsolated {
                        self.restarting -= 1
                        self.reconcile()
                    }
                }
            }
        }
    }

    // MARK: Updates

    /// What `mole update check --json --asset Mole.dmg` says: a release counts once it carries the app.
    struct Update: Decodable, Equatable {
        let latest: String
        let available: Bool
        let url: URL
    }

    enum UpdateState: Equatable {
        case unknown, checking
        case checked(Update)
        case failed(String)
    }

    private(set) var update = UpdateState.unknown

    /// On, the app looks for a newer release as it opens and once a day.
    var checksForUpdates: Bool = UserDefaults.standard.object(forKey: "updates.automatic") as? Bool ?? true {
        didSet {
            UserDefaults.standard.set(checksForUpdates, forKey: "updates.automatic")
            if checksForUpdates { Task { await checkForUpdate() } }
        }
    }

    /// The newer release the last check that worked found: a check under way, or one that failed, does not take it back.
    private(set) var newerRelease: Update?

    func checkForUpdate() async {
        guard update != .checking else { return }
        update = .checking
        let r = await run(["update", "check", "--json", "--asset", "Mole.dmg"])
        if r.ok, let found = try? JSONDecoder().decode(Update.self, from: Data(r.out.utf8)) {
            update = .checked(found)
            newerRelease = found.available ? found : nil
        } else {
            let why = Self.reason(r.said)
            update = .failed(why.isEmpty ? "The mole CLI did not run." : why)
        }
    }

    /// Runs for as long as the app does.
    func watchForUpdates() async {
        while !Task.isCancelled {
            if checksForUpdates { await checkForUpdate() }
            // A check that failed (offline as the app opened) is tried again within the hour.
            var wait = Duration.seconds(24 * 60 * 60)
            if case .failed = update { wait = .seconds(60 * 60) }
            try? await Task.sleep(for: wait)
        }
    }

    private let cli = Bundle.main.bundleURL.appending(path: "Contents/Helpers/mole")
    private var process: Process?
    /// Daemons stopped for a restart that have not exited yet: nothing else may start the next one meanwhile.
    private var restarting = 0
    private var login: Process?
    private var answers: FileHandle?
    private var refreshes = 0
    private var lines = 0
    private var retry: Task<Void, Never>?

    // MARK: State

    func refresh() async {
        // Several ask at once (the dashboard, a sign-in, the menu): only the newest answer is kept.
        refreshes += 1
        let current = refreshes
        let who = await run(["whoami", "--json"])
        guard current == refreshes else { return }
        retry?.cancel()
        retry = nil
        if who.ok, let said = try? JSONDecoder().decode(Identity.self, from: Data(who.out.utf8)) {
            identity = said
            unreachable = ""
        } else if who.said.hasPrefix("error: query "), !who.said.contains("status 401"), !who.said.contains("run `login` again") {
            // The tower did not answer: that is not being signed out (a login that can no longer be refreshed is), and the daemon keeps its own connection.
            unreachable = Self.reason(who.said)
            retry = Task {
                try? await Task.sleep(for: .seconds(5))
                if !Task.isCancelled { await refresh() }
            }
        } else {
            (identity, unreachable) = (nil, "")
        }
        if identity == nil {
            (mine, reachable, tunnelsError, traffic) = (nil, nil, "", nil)
            theirs = [:]
        } else if unreachable.isEmpty {
            async let own = run(["tunnel", "list", "--json"])
            async let all = run(["list", "--json"])
            async let carried = run(["traffic", "--json", "--step", "1h", "--by", "type"])
            var (o, a, c) = await (own, all, carried)
            // A tower from before peer-to-peer was counted refuses the grouping: its numbers are all relayed.
            if !c.ok, c.said.contains("unknown group_by") { c = await run(["traffic", "--json", "--step", "1h"]) }
            guard current == refreshes else { return }
            if let t = try? JSONDecoder().decode(Traffic.self, from: Data(c.out.utf8)) { traffic = t }
            trafficError = c.ok ? "" : Self.reason(c.said)
            if let m = try? JSONDecoder().decode(TunnelList.self, from: Data(o.out.utf8)),
               let r = try? JSONDecoder().decode(TunnelList.self, from: Data(a.out.utf8)) {
                (mine, reachable, tunnelsError) = (m, r, "")
            } else {
                let said = Self.reason(o.ok ? a.said : o.said)
                tunnelsError = said.isEmpty ? "The tunnels could not be read." : said
            }
        }
        reconcile()
    }

    /// Reads another machine's tunnels; one this sign-in may not manage keeps what was known of it.
    func loadTunnels(of client: String) async {
        let r = await run(["tunnel", "list", "--json", "--client", client])
        if r.ok, let list = try? JSONDecoder().decode(TunnelList.self, from: Data(r.out.utf8)) { theirs[client] = list }
    }

    /// Adds a tunnel to this Mac, or to the machine named, as `mole tunnel add` does; what the CLI said when it refused, or nothing.
    func addTunnel(on client: String = "", target: String, name: String, udp: Bool, mode: String, proxyProtocol: String, directOnly: Bool) async -> String {
        var arguments = ["tunnel", "add", "--json"]
        if !name.isEmpty { arguments += ["--name", name] }
        if !mode.isEmpty { arguments += ["--mode", mode] }
        if mode == "direct", directOnly { arguments.append("--direct-only") }
        if udp { arguments += ["--protocol", "udp"] }
        if !udp, !proxyProtocol.isEmpty { arguments += ["--proxy-protocol", proxyProtocol] }
        return await change(arguments + ["--", target], on: client)
    }

    /// Changes a tunnel in place, so it keeps its id; what the CLI said when it refused, or nothing.
    func editTunnel(_ id: String, on client: String = "", target: String, name: String, mode: String, proxyProtocol: String, directOnly: Bool?) async -> String {
        // An empty PROXY protocol turns the header off; an empty name or mode leaves them as they are.
        var arguments = ["tunnel", "edit", "--target", target, "--proxy-protocol", proxyProtocol]
        if !name.isEmpty { arguments += ["--name", name] }
        if !mode.isEmpty { arguments += ["--mode", mode] }
        // Only a direct tunnel has it, and the tower clears it itself when the mode becomes relayed.
        // nil is unchanged, and sends nothing: a tower older than the option refuses a field it does not know.
        if mode == "direct", let directOnly { arguments.append("--direct-only=\(directOnly)") }
        return await change(arguments + ["--", id], on: client)
    }

    /// Removes a tunnel by id; what the CLI said when it refused, or nothing.
    func removeTunnel(_ id: String, on client: String = "") async -> String {
        await change(["tunnel", "remove", "--", id], on: client)
    }

    /// client is the machine the tunnel is on, empty for this Mac.
    private func change(_ arguments: [String], on client: String) async -> String {
        var arguments = arguments
        if !client.isEmpty { arguments.insert(contentsOf: ["--client", client], at: 2) }
        let done = await run(arguments)
        await refresh()
        if !client.isEmpty { await loadTunnels(of: client) }
        if done.ok { return "" }
        return done.said.isEmpty ? "The mole CLI did not run." : Self.reason(done.said)
    }

    /// The tower's address as the CLI takes it: a bare name is https.
    var towerURL: URL? {
        let typed = tower.trimmingCharacters(in: .whitespaces)
        guard !typed.isEmpty, let url = URL(string: typed.contains("://") ? typed : "https://" + typed),
              ["http", "https"].contains(url.scheme), url.host() != nil else { return nil }
        return url
    }

    // MARK: Signing in

    /// Signs this Mac in: the CLI opens the browser or asks here, through `question`.
    func signIn() {
        guard !signingIn else { return }
        guard let url = towerURL else {
            signInError = "That is not a tower address. It looks like tower.example.com."
            return
        }
        let p = Process()
        p.executableURL = cli
        p.arguments = ["login", "--tower", url.absoluteString, "--ask-json"]
        let input = Pipe(), output = Pipe(), errors = Pipe()
        p.standardInput = input
        p.standardOutput = output
        p.standardError = errors
        var pending = Data(), said = ""
        output.fileHandleForReading.readabilityHandler = { handle in
            let data = handle.availableData
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    pending.append(data)
                    while let end = pending.firstIndex(of: 0x0A) {
                        let line = pending[pending.startIndex..<end]
                        pending.removeSubrange(pending.startIndex...end)
                        if let q = try? JSONDecoder().decode(Question.self, from: line), p === self.login {
                            self.question = q
                            NSApp.activate()
                        }
                    }
                }
            }
        }
        errors.fileHandleForReading.readabilityHandler = { handle in
            let text = String(decoding: handle.availableData, as: UTF8.self)
            DispatchQueue.main.async { said += text }
        }
        p.terminationHandler = { ended in
            output.fileHandleForReading.readabilityHandler = nil
            errors.fileHandleForReading.readabilityHandler = nil
            // Its reason is often its last words, written as it exits: read them before it is judged.
            let rest = String(decoding: errors.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    said += rest
                    guard ended === self.login else { return }
                    self.login = nil
                    self.answers = nil
                    self.signingIn = false
                    self.question = nil
                    if ended.terminationStatus == 0 {
                        self.signIns += 1
                        Task { await self.refresh() }
                    } else {
                        self.signInError = Self.reason(said.split(whereSeparator: \.isNewline).last.map(String.init) ?? "Signing in did not finish.")
                    }
                }
            }
        }
        do {
            try p.run()
            login = p
            answers = input.fileHandleForWriting
            signingIn = true
            signInError = ""
        } catch {
            signInError = error.localizedDescription
        }
    }

    /// Answers `question`.
    func answer(_ text: String) {
        guard question != nil, let answers else { return }
        question = nil
        try? answers.write(contentsOf: Data((text + "\n").utf8))
    }

    func cancelSignIn() {
        let ending = login
        // The CLI waiting for an answer does not see the signal: the end of its input is what cancels it.
        try? answers?.close()
        login = nil
        answers = nil
        signingIn = false
        question = nil
        ending?.terminate()
    }

    func signOut() async {
        _ = await run(["logout"])
        await refresh()
    }

    /// Names this Mac at the tower; an empty name returns to the one it reports. Returns what went wrong.
    func rename(_ name: String) async -> String? {
        let done = await run(["rename", "--", name])
        await refresh()
        return done.ok ? nil : done.said
    }

    /// Takes this Mac off the account: its client and tunnels at the tower, then the sign-in,
    /// since a daemon still signed in would register it again. Returns what went wrong.
    func removeThisMac() async -> String? {
        stop()
        let removed = await run(["unregister", "--yes"])
        guard removed.ok else { await refresh(); return removed.said }
        await signOut()
        return nil
    }

    /// Where tunnels are managed in a browser, as the tower says: its own console, a portal it names
    /// instead, or nil when it has none.
    var console: URL? { identity?.console.flatMap { URL(string: $0) } }

    func openConsole() {
        if let console { NSWorkspace.shared.open(console) }
    }

    // MARK: The daemon

    /// For quitting: the daemon gets its signal and the time to leave the tower cleanly.
    /// shortcut: a crash of the app leaves the daemon running, a launchd agent when that matters.
    func stopAndWait() {
        cancelSignIn()
        exporters.values.forEach { $0.terminate() }
        exporters = [:]
        let ending = process
        stop()
        ending?.waitUntilExit()
    }

    private func reconcile() {
        if serving, !signedOut { start() } else { stop() }
        if identity == nil {
            exporters.values.forEach { $0.terminate() }
            exporters = [:]
        } else {
            for id in binds.keys where exporters[id] == nil && bindErrors[id] == nil { export(id) }
        }
    }

    // MARK: Other machines' tunnels, bound here

    /// Where another machine's tunnel is kept reachable on this Mac, by tunnel id: "tcp:127.0.0.1:15432" or
    /// "uds:/path". `mole export` runs for each while the app is open and signed in. Kept across launches.
    private(set) var binds: [String: String] = UserDefaults.standard.dictionary(forKey: "binds") as? [String: String] ?? [:]
    /// Why a binding's `mole export` ended, by tunnel id.
    private(set) var bindErrors: [String: String] = [:]
    private var exporters: [String: Process] = [:]

    /// Binds a tunnel to a place on this Mac, or with nil lets it go.
    func bind(_ id: String, to place: String?) {
        exporters.removeValue(forKey: id)?.terminate()
        bindErrors[id] = nil
        binds[id] = place
        UserDefaults.standard.set(binds, forKey: "binds")
        if place != nil { export(id) }
    }

    private func export(_ id: String) {
        guard let place = binds[id] else { return }
        let p = Process()
        p.executableURL = cli
        p.arguments = ["export", "--\(place.prefix(3))", String(place.dropFirst(4)), "--", id]
        let errors = Pipe()
        p.standardOutput = FileHandle.nullDevice
        p.standardError = errors
        p.standardInput = FileHandle.nullDevice
        p.terminationHandler = { p in
            let said = String(data: errors.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
            DispatchQueue.main.async {
                // Let go of or replaced meanwhile: its end is expected.
                guard self.exporters[id] === p else { return }
                self.exporters[id] = nil
                // shortcut: an export that ends is not started again until it is bound again or the app relaunches, a retry when that matters.
                self.bindErrors[id] = Self.reason(said.split(whereSeparator: \.isNewline).last.map(String.init) ?? "It stopped.")
            }
        }
        guard (try? p.run()) != nil else {
            bindErrors[id] = "The mole CLI did not run."
            return
        }
        exporters[id] = p
    }

    private func start() {
        guard process == nil, restarting == 0 else { return }
        let p = Process()
        p.executableURL = cli
        p.arguments = ["daemon", "--stats-json"] + (reporting ? [] : ["--disable-traffic-report"])
        let pipe = Pipe()
        p.standardOutput = pipe
        p.standardError = pipe
        // A line can arrive in two reads: what follows the last newline waits for the rest.
        var pending = Data(), last: String?
        let take = { (data: Data) in
            pending.append(data)
            guard let end = pending.lastIndex(of: 0x0A) else { return }
            let lines = String(decoding: pending[pending.startIndex...end], as: UTF8.self).split(whereSeparator: \.isNewline).map(String.init)
            pending.removeSubrange(pending.startIndex...end)
            // The counters come on the same pipe as what it says: they are numbers to show, not lines to read.
            let said = lines.filter { line in
                guard line.hasPrefix("{\"stats\":") else { return true }
                if let s = try? JSONDecoder().decode([String: Served].self, from: Data(line.utf8))["stats"] { self.served = s }
                return false
            }
            guard !said.isEmpty else { return }
            last = said.last ?? last
            self.logs = Array((self.logs + said.map { self.lines += 1; return Line(id: self.lines, text: $0) }).suffix(300))
        }
        pipe.fileHandleForReading.readabilityHandler = { handle in
            let data = handle.availableData
            DispatchQueue.main.async {
                MainActor.assumeIsolated { take(data) }
            }
        }
        p.terminationHandler = { ended in
            pipe.fileHandleForReading.readabilityHandler = nil
            // Why it ended is its last line, written as it exits: read it before saying why.
            let rest = pipe.fileHandleForReading.readDataToEndOfFile()
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    take(rest + [0x0A])
                    self.ended(ended, saying: last)
                }
            }
        }
        do {
            try p.run()
            process = p
            (served, sampled) = (nil, nil)
            sampler?.cancel()
            sampler = Task {
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(2))
                    if !Task.isCancelled { sample() }
                }
            }
            daemon = .running
        } catch {
            daemon = .failed(error.localizedDescription)
        }
    }

    private func stop() {
        guard let p = process else {
            daemon = .stopped
            return
        }
        process = nil
        sampler?.cancel()
        daemon = .stopped
        p.terminate()
    }

    private func ended(_ p: Process, saying last: String?) {
        // One that was stopped is no longer the current one.
        guard p === process else { return }
        process = nil
        sampler?.cancel()
        daemon = .failed(Self.reason(last ?? "mole daemon ended (\(p.terminationStatus))"))
        Task {
            try? await Task.sleep(for: .seconds(5))
            if case .failed = daemon { await refresh() }
        }
    }

    /// Runs the CLI once: whether it worked, what it printed, and the last line it said on stderr (its `error:` when it failed).
    private func run(_ arguments: [String]) async -> (ok: Bool, out: String, said: String) {
        let cli = cli
        return await Task.detached {
            let p = Process()
            p.executableURL = cli
            p.arguments = arguments
            let out = Pipe(), errors = Pipe()
            p.standardOutput = out
            p.standardError = errors
            p.standardInput = FileHandle.nullDevice
            guard (try? p.run()) != nil else { return (false, "", "") }
            // The CLI waits on a silent tower for as long as the connection hangs: it is given 20 seconds.
            let began = ContinuousClock.now
            DispatchQueue.global().asyncAfter(deadline: .now() + 20) { if p.isRunning { p.terminate() } }
            // shortcut: stderr is read after stdout, so more than a pipe of it (64 KB) would stall the CLI; read both at once if a command turns verbose.
            let data = out.fileHandleForReading.readDataToEndOfFile()
            let said = String(decoding: errors.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
            p.waitUntilExit()
            if p.terminationStatus != 0, ContinuousClock.now - began >= .seconds(20) {
                return (false, "", "error: query the tower: no answer in 20 seconds")
            }
            return (p.terminationStatus == 0, String(decoding: data, as: UTF8.self), said.split(whereSeparator: \.isNewline).last.map(String.init) ?? "")
        }.value
    }

    /// The CLI's last line as a person reads it: the tower's own reason when it gave one as JSON.
    nonisolated static func reason(_ line: String) -> String {
        if let detail = line.firstMatch(of: /"detail":"((?:[^"\\]|\\.)*)"/)?.1, !detail.isEmpty {
            return detail.prefix(1).uppercased() + detail.dropFirst() + "."
        }
        return line.hasPrefix("error: ") ? String(line.dropFirst(7)) : line
    }
}

// MARK: - The daemon's state, as a colour and a sentence

extension Mole {
    /// A tower that does not answer says nothing either way: the CLI asks it only when a login is stored.
    var signedOut: Bool { identity == nil && unreachable.isEmpty }

    var title: String {
        if identity == nil { return unreachable.isEmpty ? "Not signed in" : "Tower unreachable" }
        switch daemon {
        case .running: return "Serving"
        case .stopped: return "Off"
        case .failed: return "Stopped"
        }
    }

    /// The tower's host name, as a person knows it.
    var towerHost: String {
        URL(string: identity?.tower ?? "")?.host() ?? identity?.tower ?? ""
    }

    var detail: String {
        guard identity != nil else { return unreachable.isEmpty ? "Sign in to connect this Mac" : "Trying again shortly" }
        return person.isEmpty ? towerHost : "\(person) on \(towerHost)"
    }

    /// Who is signed in, as the tower names them; never an id, which says nothing to a person.
    var person: String {
        [identity?.name, identity?.username].compactMap { $0 }.first { !$0.isEmpty } ?? ""
    }

    var tint: Color {
        if identity == nil { return .gray }
        switch daemon {
        case .running: return .green
        case .stopped: return .gray
        case .failed: return .red
        }
    }

    /// What stopped the daemon, when it is more than being turned off.
    var problem: String {
        if !unreachable.isEmpty { return unreachable }
        if case .failed(let why) = daemon, !signedOut { return why }
        return ""
    }
}

extension Badge {
    /// The daemon's badge, as the menu bar panel and the dashboard show it.
    @MainActor init(mole: Mole, size: CGFloat) {
        self.init(image: .mole(filled: mole.daemon == .running, size: size * 0.55), on: mole.daemon == .running && mole.identity != nil, tint: mole.tint, size: size)
    }
}
