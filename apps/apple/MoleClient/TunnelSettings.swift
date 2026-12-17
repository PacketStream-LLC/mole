import SwiftUI

/// Settings' Tunnels tab: the machines of the project on the left, the selected one's tunnels on the right.
/// This Mac's are added and removed here, and so are another machine's where the tower lets this sign-in
/// manage them; another machine's can also be bound to a port or a socket on this Mac.
struct TunnelSettings: View {
    /// The list's row for this Mac, which has no client id until the tower gives it one.
    private static let thisMac = ""

    @Environment(Mole.self) private var mole
    @State private var machine = TunnelSettings.thisMac
    @State private var selected: String?
    @State private var adding = false
    @State private var editing: Mole.TunnelList.Row?
    @State private var removing: Mole.TunnelList.Row?
    @State private var removeError = ""
    @State private var binding: Mole.TunnelList.Row?
    @State private var port = ""

    var body: some View {
        Group {
            if mole.signedOut {
                ContentUnavailableView("Not Signed In", systemImage: "person.crop.circle", description: Text("Sign in under Account to see and add tunnels."))
            } else if let mine = mole.mine, let reachable = mole.reachable {
                HStack(spacing: 0) {
                    machines(reachable).frame(width: 190)
                    Divider()
                    tunnels(mine, reachable)
                }
            } else if mole.tunnelsError.isEmpty {
                // Until the lists have been read there is nothing to say of them, not even that they are empty.
                ProgressView().controlSize(.small).frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ContentUnavailableView("Tunnels Unavailable", systemImage: "exclamationmark.triangle", description: Text(mole.tunnelsError))
            }
        }
        .frame(minHeight: 380)
        // While it is open it follows tunnels added elsewhere: the console, the CLI, another machine.
        .task {
            while !Task.isCancelled {
                await mole.refresh()
                try? await Task.sleep(for: .seconds(5))
            }
        }
        // The selected machine's own list says which of its tunnels this sign-in may change.
        .task(id: machine) {
            while !Task.isCancelled, machine != Self.thisMac {
                await mole.loadTunnels(of: machine)
                try? await Task.sleep(for: .seconds(5))
            }
        }
        .sheet(isPresented: $adding) { AddTunnelSheet(client: machine) }
        .sheet(item: $editing) { AddTunnelSheet(editing: $0, client: machine) }
        .confirmationDialog("Remove \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), presenting: removing) { tunnel in
            Button("Remove", role: .destructive) { Task { removeError = await mole.removeTunnel(tunnel.id, on: machine) } }
        } message: { _ in
            Text("It stops being reachable, and whoever is connected through it is cut off.")
        }
        .alert("Could not remove the tunnel", isPresented: Binding(get: { !removeError.isEmpty }, set: { if !$0 { removeError = "" } })) {
        } message: {
            Text(removeError)
        }
        .alert("Bind \(binding?.name ?? "") to a Port", isPresented: Binding(get: { binding != nil }, set: { if !$0 { binding = nil } }), presenting: binding) { tunnel in
            TextField("Port", text: $port)
            Button("Bind") { mole.bind(tunnel.id, to: "\(tunnel.udp ? "udp" : "tcp"):127.0.0.1:\(port)") }
                .disabled(!(Int(port).map { (1...65535).contains($0) } ?? false))
            Button("Cancel", role: .cancel) {}
        } message: { tunnel in
            Text("\(tunnel.udp ? "UDP packets" : "Connections") to this port on this Mac go to the tunnel, while mole is open.")
        }
    }

    /// This Mac first, then every other machine that serves a tunnel in the project.
    private func machines(_ list: Mole.TunnelList) -> some View {
        let others = Dictionary(grouping: list.tunnels.filter { $0.client_id != list.client_id || list.client_id.isEmpty }, by: \.client_id)
            .map { (id: $0.key, name: $0.value.first?.client_name ?? "Another machine", online: $0.value.first?.client_connected) }
            .sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
        return List(selection: Binding(get: { machine }, set: { machine = $0 ?? Self.thisMac; selected = nil })) {
            machineRow("This Mac", "desktopcomputer", online: mole.daemon == .running).tag(Self.thisMac)
            ForEach(others, id: \.id) { other in
                machineRow(other.name, "server.rack", online: other.online).tag(other.id)
            }
        }
    }

    /// A machine and, where the tower says, a dot for whether it is on the tower now.
    private func machineRow(_ name: String, _ symbol: String, online: Bool?) -> some View {
        HStack {
            Label(name, systemImage: symbol)
            Spacer(minLength: 4)
            if let online {
                Circle().fill(online ? .green : .gray).frame(width: 8, height: 8)
                    .accessibilityLabel(online ? "Online" : "Offline")
                    .help(online ? "Online" : "Offline")
            }
        }
    }

    /// The selected machine's tunnels, and under them what can be done: add and remove for this Mac's.
    @ViewBuilder private func tunnels(_ mine: Mole.TunnelList, _ reachable: Mole.TunnelList) -> some View {
        let own = machine == Self.thisMac
        let registered = !mine.client_id.isEmpty
        // Before the tower has given this Mac an id the CLI lists everything reachable: none of it is known to be this Mac's.
        // The tower gives a tunnel's target only to who may manage it: that is how another machine's are known to be this person's.
        let theirs = own ? nil : mole.theirs[machine].flatMap { $0.tunnels.contains { $0.target != nil } ? $0.tunnels : nil }
        let manage = own ? registered : theirs != nil
        let rows = own ? (registered ? mine.tunnels : []) : theirs ?? reachable.tunnels.filter { $0.client_id == machine }
        VStack(spacing: 0) {
            List(selection: $selected) {
                ForEach(rows) { tunnel in
                    row(tunnel).tag(tunnel.id)
                }
            }
            // A right click acts on the row under it; a double click edits, as lists on the Mac do.
            .contextMenu(forSelectionType: String.self) { ids in
                if let tunnel = rows.first(where: { ids.contains($0.id) }) { menu(tunnel, own: own, manage: manage) }
            } primaryAction: { ids in
                if manage { editing = rows.first { ids.contains($0.id) } }
            }
            .overlay {
                if own, !registered {
                    ContentUnavailableView {
                        Label("This Mac Is Not on the Tower Yet", systemImage: "desktopcomputer")
                    } description: {
                        Text(mole.serving ? "Waiting for the tower to register it." : "Start serving once: tunnels can be added after that.")
                    } actions: {
                        if !mole.serving { Button("Start") { mole.serving = true } }
                    }
                } else if rows.isEmpty {
                    ContentUnavailableView("No Tunnels", systemImage: "arrow.left.arrow.right", description: Text(own ? "Add one to make a port on this Mac, or something it reaches, available through the tower." : "This machine serves none any more."))
                }
            }
            Divider()
            // Under the list, as System Settings puts its add and remove.
            HStack(spacing: 12) {
                if own || manage {
                    Button { adding = true } label: { Image(systemName: "plus") }
                        .disabled(!manage).help("Add a tunnel").accessibilityLabel("Add Tunnel")
                    Button { removing = rows.first { $0.id == selected } } label: { Image(systemName: "minus") }
                        .disabled(selected == nil).help("Remove the selected tunnel").accessibilityLabel("Remove Tunnel")
                }
                Spacer()
                if let tunnel = rows.first(where: { $0.id == selected }) {
                    Menu { menu(tunnel, own: own, manage: manage) } label: { Image(systemName: "ellipsis.circle") }
                        .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
                        .accessibilityLabel("Actions for \(tunnel.name)")
                }
            }
            .buttonStyle(.borderless)
            .padding(.horizontal, 12).padding(.vertical, 8)
        }
    }

    private func row(_ tunnel: Mole.TunnelList.Row) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(tunnel.name)
            Group {
                if let problem = mole.bindErrors[tunnel.id] {
                    Text(problem).foregroundStyle(.red)
                } else if let place = mole.binds[tunnel.id] {
                    // "tcp:127.0.0.1:15432", "udp:127.0.0.1:15353" or "uds:/path", shown without its kind.
                    Text("Bound to \(String(place.dropFirst(4)))")
                } else {
                    Text([tunnel.target, tunnel.udp ? "UDP" : nil, tunnel.direct_only == true ? "Direct only" : tunnel.mode.capitalized, tunnel.proxy_protocol.map { "PROXY \($0)" }].compactMap { $0 }.joined(separator: " · "))
                }
            }
            .font(.caption).foregroundStyle(.secondary)
        }
        .padding(.vertical, 2)
    }

    /// What can be done with a tunnel: another machine's is bound here, and one this sign-in manages is edited and removed.
    @ViewBuilder private func menu(_ tunnel: Mole.TunnelList.Row, own: Bool, manage: Bool) -> some View {
        if !own {
            if mole.binds[tunnel.id] == nil {
                Button("Bind to Port…") {
                    port = ""
                    binding = tunnel
                }
                // A socket carries a stream, not datagrams.
                if !tunnel.udp { Button("Export to Socket…") { exportSocket(tunnel) } }
            } else {
                Button("Stop Binding") { mole.bind(tunnel.id, to: nil) }
            }
            Divider()
        }
        if manage {
            Button("Edit…") { editing = tunnel }
            Divider()
        }
        Button("Copy ID") { copy(tunnel.id) }
        // It pipes a stream, so it refuses a UDP tunnel.
        if !tunnel.udp { Button("Copy Connect Command") { copy("mole connect \(tunnel.id)") } }
        if manage {
            Divider()
            Button("Remove…", role: .destructive) { removing = tunnel }
        }
    }

    /// Asks where the socket goes; whoever can open that file reaches the tunnel.
    private func exportSocket(_ tunnel: Mole.TunnelList.Row) {
        let panel = NSSavePanel()
        panel.nameFieldStringValue = "\(tunnel.name).sock"
        panel.prompt = "Export"
        panel.message = "Connections to this socket go to the tunnel, while mole is open."
        guard panel.runModal() == .OK, let url = panel.url else { return }
        mole.bind(tunnel.id, to: "uds:\(url.path)")
    }

    private func copy(_ text: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }
}

/// A new tunnel on this Mac or on the machine named, or one of its tunnels being changed: what `mole tunnel add` and `edit` take,
/// and what the CLI says when it refuses.
struct AddTunnelSheet: View {
    @Environment(Mole.self) private var mole
    @Environment(\.dismiss) private var dismiss
    private let editing: Mole.TunnelList.Row?
    /// The machine the tunnel is on, empty for this Mac.
    private let client: String
    @State private var target: String
    @State private var name: String
    @State private var udp: Bool
    @State private var mode: String
    @State private var proxyProtocol: String
    @State private var directOnly: Bool

    init(editing: Mole.TunnelList.Row? = nil, client: String = "") {
        self.editing = editing
        self.client = client
        _target = State(initialValue: editing?.target ?? "")
        _name = State(initialValue: editing?.name ?? "")
        _udp = State(initialValue: editing?.udp ?? false)
        _mode = State(initialValue: editing?.mode ?? "")
        _proxyProtocol = State(initialValue: editing?.proxy_protocol ?? "")
        _directOnly = State(initialValue: editing?.direct_only ?? false)
    }

    @State private var busy = false
    @State private var error = ""

    var body: some View {
        let typed = target.trimmingCharacters(in: .whitespaces)
        let wrong = Self.problem(target: typed)
        VStack(spacing: 0) {
            Form {
                Section {
                    TextField(text: $target, prompt: Text(verbatim: "8080")) {
                        Text("Target")
                        Text(client.isEmpty ? "A port on this Mac, or host:port as this Mac reaches it, such as 10.0.0.5:22." : "A port on that machine, or host:port as that machine reaches it, such as 10.0.0.5:22.")
                    }
                    TextField(text: $name, prompt: Text(verbatim: wrong.isEmpty ? Self.port(typed) + (udp ? "-udp" : "") : "")) {
                        Text("Name")
                        Text(udp ? "How it is listed. Left empty, it is the port and -udp." : "How it is listed. Left empty, it is the port.")
                    }
                    Picker(selection: $udp) {
                        Text("TCP").tag(false)
                        Text("UDP").tag(true)
                    } label: {
                        Text("Protocol")
                        Text(editing == nil ? "What the service speaks. It cannot be changed later." : "Fixed. Add another tunnel for the other one.")
                    }
                    .disabled(editing != nil)
                } footer: {
                    if !typed.isEmpty, !wrong.isEmpty { Text(wrong).foregroundStyle(.red) }
                }
                Section {
                    Picker("Mode", selection: $mode) {
                        // A tunnel that exists has a mode already; only a new one can leave it to the tower.
                        if editing == nil { Text("Tower's Default").tag("") }
                        Text("Relayed").tag("relayed")
                        Text("Direct").tag("direct")
                    }
                    if mode == "direct" {
                        Toggle(isOn: $directOnly) {
                            Text("Never fall back to relayed")
                            Text("If a peer-to-peer connection cannot be made, the connection fails instead of going through a mole server.")
                        }
                    }
                    // The header opens a connection, which UDP has none of.
                    if !udp {
                        Picker(selection: $proxyProtocol) {
                            Text("Off").tag("")
                            Text("Version 1").tag("v1")
                            Text("Version 2").tag("v2")
                        } label: {
                            Text("PROXY Protocol")
                            Text("Tells the service who connected. Only for a service that expects it.")
                        }
                    }
                } footer: {
                    Text(modeNote)
                }
                if !error.isEmpty {
                    Section { Text(error).foregroundStyle(.red).textSelection(.enabled) }
                }
            }
            .formStyle(.grouped)
            HStack {
                Spacer()
                if busy { ProgressView().controlSize(.small) }
                Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction).disabled(busy)
                Button(editing == nil ? "Add" : "Save") {
                    busy = true
                    Task {
                        let name = name.trimmingCharacters(in: .whitespaces)
                        if let editing {
                            error = await mole.editTunnel(editing.id, on: client, target: typed, name: name, mode: mode, proxyProtocol: proxyProtocol, directOnly: directOnly == (editing.direct_only ?? false) ? nil : directOnly)
                        } else {
                            error = await mole.addTunnel(on: client, target: typed, name: name, udp: udp, mode: mode, proxyProtocol: proxyProtocol, directOnly: directOnly)
                        }
                        busy = false
                        if error.isEmpty { dismiss() }
                    }
                }
                .keyboardShortcut(.defaultAction)
                .disabled(busy || !wrong.isEmpty)
            }
            .padding(16)
        }
        .frame(width: 560, height: 580)
        .interactiveDismissDisabled(busy)
    }

    private var modeNote: String {
        switch mode {
        case "relayed": "Relayed: traffic goes through a mole server. It works from anywhere, and neither side learns the other's address."
        case "direct" where directOnly: "Direct: the two sides connect to each other, and never through a mole server. Each side's address is shown to the other."
        case "direct": "Direct: the two sides connect to each other, and fall back to relayed when they cannot. Each side's address is shown to the other."
        default: "The tower chooses: direct, where the two sides connect to each other and fall back to relayed when they cannot. Each side's address is shown to the other."
        }
    }

    /// What is wrong with a target; the CLI stores whatever it is given, so the port or host:port is checked here.
    nonisolated static func problem(target: String) -> String {
        let said = "A target is a port, such as 8080, or a host and port, such as 10.0.0.5:22."
        guard !target.isEmpty, !target.hasPrefix("-"), !target.contains(where: \.isWhitespace) else { return said }
        let port = port(target)
        guard port.allSatisfy({ $0.isASCII && $0.isNumber }), let n = Int(port), (1...65535).contains(n) else { return "The port is a number from 1 to 65535." }
        // What is left is nothing, for a bare port, or a host and its colon.
        let host = target.dropLast(port.count)
        return host.isEmpty || host.count > 1 ? "" : said
    }

    /// What follows the last colon: the port, and the name the CLI gives a tunnel left unnamed.
    nonisolated static func port(_ target: String) -> String {
        String(target[(target.lastIndex(of: ":").map(target.index(after:)) ?? target.startIndex)...])
    }
}

