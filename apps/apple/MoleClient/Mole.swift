import AppKit
import Observation

/// The mole CLI inside the app, and the daemon it runs. Everything mole does stays in the CLI:
/// this starts it and reads what it prints.
@MainActor @Observable final class Mole {
    static let shared = Mole()

    struct Tunnel: Identifiable {
        let id, name, mode: String
    }

    enum Daemon: Equatable {
        case stopped, running
        /// It ended on its own, with its last line; it is started again shortly.
        case failed(String)
    }

    /// What `mole whoami` says, or nil when signed out.
    private(set) var identity: [String: String]?
    private(set) var tunnels: [Tunnel] = []
    private(set) var daemon = Daemon.stopped

    /// Whether the daemon should run while signed in. Kept across launches.
    var serving: Bool = UserDefaults.standard.object(forKey: "serving") as? Bool ?? true {
        didSet {
            UserDefaults.standard.set(serving, forKey: "serving")
            reconcile()
        }
    }

    private let cli = Bundle.main.bundleURL.appending(path: "Contents/Helpers/mole")
    private var process: Process?
    private var lastLine = ""

    func refresh() async {
        let who = await run(["whoami"])
        identity = who.ok ? Self.fields(who.out) : nil
        if identity != nil {
            let list = await run(["tunnel", "list"])
            tunnels = list.ok ? Self.tunnels(list.out) : []
        } else {
            tunnels = []
        }
        reconcile()
    }

    /// Sign-in continues in Terminal: the CLI opens the browser and asks what the tower wants there.
    func signIn(tower: String) throws {
        guard let url = URL(string: tower), ["http", "https"].contains(url.scheme), url.host() != nil else {
            throw CocoaError(.fileReadInvalidFileName, userInfo: [NSLocalizedDescriptionKey: "That is not a tower address. It looks like https://tower.example.com."])
        }
        let quote = { (s: String) in "'" + s.replacing("'", with: "'\\''") + "'" }
        let script = FileManager.default.temporaryDirectory.appending(path: "mole-login.command")
        try "#!/bin/sh\nexec \(quote(cli.path)) login --tower \(quote(url.absoluteString))\n"
            .write(to: script, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: script.path)
        NSWorkspace.shared.open(script)
    }

    func signOut() async {
        _ = await run(["logout"])
        await refresh()
    }

    /// For quitting: the daemon gets its signal and the time to leave the tower cleanly.
    /// shortcut: a crash of the app leaves the daemon running, a launchd agent when that matters.
    func stopAndWait() {
        let ending = process
        stop()
        ending?.waitUntilExit()
    }

    private func reconcile() {
        if serving, identity != nil { start() } else { stop() }
    }

    private func start() {
        guard process == nil else { return }
        let p = Process()
        p.executableURL = cli
        p.arguments = ["daemon"]
        let pipe = Pipe()
        p.standardOutput = pipe
        p.standardError = pipe
        pipe.fileHandleForReading.readabilityHandler = { handle in
            let text = String(decoding: handle.availableData, as: UTF8.self)
            guard let line = text.split(whereSeparator: \.isNewline).last else { return }
            Task { @MainActor in self.lastLine = String(line) }
        }
        p.terminationHandler = { ended in
            pipe.fileHandleForReading.readabilityHandler = nil
            Task { @MainActor in self.ended(ended) }
        }
        do {
            try p.run()
            process = p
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
        daemon = .stopped
        p.terminate()
    }

    private func ended(_ p: Process) {
        // One that was stopped is no longer the current one.
        guard p === process else { return }
        process = nil
        daemon = .failed(lastLine.isEmpty ? "mole daemon ended (\(p.terminationStatus))" : lastLine)
        Task {
            try? await Task.sleep(for: .seconds(5))
            if case .failed = daemon { await refresh() }
        }
    }

    private func run(_ arguments: [String]) async -> (ok: Bool, out: String) {
        let cli = cli
        return await Task.detached {
            let p = Process()
            p.executableURL = cli
            p.arguments = arguments
            let out = Pipe()
            p.standardOutput = out
            p.standardError = FileHandle.nullDevice
            p.standardInput = FileHandle.nullDevice
            guard (try? p.run()) != nil else { return (false, "") }
            let data = out.fileHandleForReading.readDataToEndOfFile()
            p.waitUntilExit()
            return (p.terminationStatus == 0, String(decoding: data, as: UTF8.self))
        }.value
    }

    /// `key:   value` lines, as whoami prints.
    nonisolated static func fields(_ text: String) -> [String: String] {
        var out: [String: String] = [:]
        for line in text.split(whereSeparator: \.isNewline) {
            let parts = line.split(separator: ":", maxSplits: 1)
            guard parts.count == 2 else { continue }
            out[String(parts[0])] = parts[1].trimmingCharacters(in: .whitespaces)
        }
        return out
    }

    /// `id<tab>name<tab>[mode]` lines, as tunnel list prints.
    nonisolated static func tunnels(_ text: String) -> [Tunnel] {
        text.split(whereSeparator: \.isNewline).compactMap { line in
            let parts = line.split(separator: "\t").map(String.init)
            guard parts.count == 3 else { return nil }
            return Tunnel(id: parts[0], name: parts[1], mode: parts[2].trimmingCharacters(in: ["[", "]"]))
        }
    }
}
