import SwiftUI

/// Settings' Tunnels tab: what this Mac serves, what else its sign-in reaches, and adding and removing.
struct TunnelSettings: View {
    private enum Tunnels { case mine, tower }

    @Environment(Mole.self) private var mole
    @Environment(\.openWindow) private var openWindow
    @State private var showing = Tunnels.mine
    @State private var adding = false
    @State private var removing: Mole.TunnelList.Row?
    @State private var removeError = ""

    var body: some View {
        ScrollView {
            if mole.signedOut {
                Panel {
                    PanelRow(symbol: "person.crop.circle", title: "Not signed in", subtitle: "Sign in under Account to see and add tunnels.") { EmptyView() }
                }
                .padding(20)
            } else {
                VStack(alignment: .leading, spacing: 10) {
                    Picker("Tunnels", selection: $showing) {
                        Text("This Mac").tag(Tunnels.mine)
                        Text("All Machines").tag(Tunnels.tower)
                    }
                    .pickerStyle(.segmented).labelsHidden()
                    .help("The tunnels this Mac serves, or every tunnel in the project this Mac is signed in to")

                    // Until the lists have been read there is nothing to say of them, not even that they are empty.
                    if let mine = mole.mine, let reachable = mole.reachable {
                        switch showing {
                        case .mine: self.mine(mine)
                        case .tower: tower(reachable)
                        }
                    } else if mole.tunnelsError.isEmpty {
                        ProgressView().controlSize(.small).frame(maxWidth: .infinity).padding(.vertical, 12)
                    }
                    if !mole.tunnelsError.isEmpty { problem(mole.tunnelsError) }
                }
                .padding(20)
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
        .sheet(isPresented: $adding) { AddTunnelSheet() }
        .confirmationDialog("Remove \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), presenting: removing) { tunnel in
            Button("Remove", role: .destructive) { Task { removeError = await mole.removeTunnel(tunnel.id) } }
        } message: { _ in
            Text("It stops being reachable, and whoever is connected through it is cut off.")
        }
        .alert("Could not remove the tunnel", isPresented: Binding(get: { !removeError.isEmpty }, set: { if !$0 { removeError = "" } })) {
        } message: {
            Text(removeError)
        }
    }

    /// What this Mac serves, and the way to add to it.
    @ViewBuilder private func mine(_ list: Mole.TunnelList) -> some View {
        let registered = !list.client_id.isEmpty
        // Before the tower has given this Mac an id the CLI lists everything reachable: none of it is known to be this Mac's.
        let rows = registered ? list.tunnels : []
        Panel {
            if !registered, mole.serving {
                PanelRow(symbol: "desktopcomputer", title: "Waiting for the tower to register this Mac", subtitle: "Tunnels can be added to it once it has.") { EmptyView() }
            } else if !registered {
                PanelRow(symbol: "desktopcomputer", title: "This Mac is not on the tower yet", subtitle: "Start serving once: the tower then knows this Mac, and tunnels can be added to it.") {
                    Button("Start") { mole.serving = true }
                }
            } else if rows.isEmpty {
                PanelRow(symbol: "arrow.left.arrow.right", title: "No tunnels on this Mac", subtitle: "Add one to make a port on this Mac, or something it reaches, available through the tower.") { EmptyView() }
            }
            ForEach(Array(rows.enumerated()), id: \.element.id) { i, tunnel in
                if i > 0 { PanelDivider() }
                PanelRow(symbol: "arrow.left.arrow.right", title: tunnel.name, subtitle: [tunnel.target, tunnel.mode.capitalized, tunnel.proxy_protocol.map { "PROXY \($0)" }].compactMap { $0 }.joined(separator: " · "), tint: mole.daemon == .running ? .green : .secondary) {
                    actions(tunnel, removable: true)
                }
            }
        }
        // At the group's foot, as System Settings puts its add buttons.
        HStack {
            Spacer()
            Button("Add Tunnel…") { adding = true }.disabled(!registered)
        }
    }

    /// Every tunnel this sign-in reaches, and the machine each is on.
    @ViewBuilder private func tower(_ list: Mole.TunnelList) -> some View {
        Panel {
            if list.tunnels.isEmpty {
                PanelRow(symbol: "server.rack", title: "No tunnels in this project", subtitle: "Only the project this Mac signed in to shows here. Add one under This Mac, or sign in again to pick another project.") {
                    Button("Sign In Again…") {
                        Setup.done = false
                        openWindow(id: Setup.windowID)
                    }
                }
            }
            ForEach(Array(list.tunnels.enumerated()), id: \.element.id) { i, tunnel in
                let own = !tunnel.client_id.isEmpty && tunnel.client_id == list.client_id
                if i > 0 { PanelDivider() }
                PanelRow(symbol: own ? "desktopcomputer" : "server.rack", title: tunnel.name, subtitle: "\(own ? "This Mac" : tunnel.client_name ?? "Another machine") · \(tunnel.mode.capitalized)") {
                    actions(tunnel, removable: own)
                }
            }
        }
    }

    /// What can be done with a tunnel; using one stays the CLI's, so its command is handed over.
    private func actions(_ tunnel: Mole.TunnelList.Row, removable: Bool) -> some View {
        Menu {
            Button("Copy ID") { copy(tunnel.id) }
            Button("Copy Connect Command") { copy("mole connect \(tunnel.id)") }
            if removable {
                Divider()
                Button("Remove…", role: .destructive) { removing = tunnel }
            }
        } label: {
            Image(systemName: "ellipsis.circle")
        }
        .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
        .accessibilityLabel("Actions for \(tunnel.name)")
    }

    private func copy(_ text: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }

    private func problem(_ text: String) -> some View {
        Label(text, systemImage: "exclamationmark.triangle.fill")
            .font(.caption).foregroundStyle(.red).textSelection(.enabled)
            .fixedSize(horizontal: false, vertical: true)
    }
}

/// A new tunnel on this Mac: what `mole tunnel add` takes, and what the CLI says when it refuses.
struct AddTunnelSheet: View {
    @Environment(Mole.self) private var mole
    @Environment(\.dismiss) private var dismiss
    @State private var target = ""
    @State private var name = ""
    @State private var mode = ""
    @State private var proxyProtocol = ""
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
                        Text("A port on this Mac, or host:port as this Mac reaches it, such as 10.0.0.5:22.")
                    }
                    TextField(text: $name, prompt: Text(verbatim: wrong.isEmpty ? Self.port(typed) : "")) {
                        Text("Name")
                        Text("How it is listed. Left empty, it is the port.")
                    }
                } footer: {
                    if !typed.isEmpty, !wrong.isEmpty { Text(wrong).foregroundStyle(.red) }
                }
                Section {
                    Picker("Mode", selection: $mode) {
                        Text("Tower's Default").tag("")
                        Text("Relayed").tag("relayed")
                        Text("Direct").tag("direct")
                    }
                    Picker(selection: $proxyProtocol) {
                        Text("Off").tag("")
                        Text("Version 1").tag("v1")
                        Text("Version 2").tag("v2")
                    } label: {
                        Text("PROXY Protocol")
                        Text("Tells the service who connected. Only for a service that expects it.")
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
                Button("Add") {
                    busy = true
                    Task {
                        error = await mole.addTunnel(target: typed, name: name.trimmingCharacters(in: .whitespaces), mode: mode, proxyProtocol: proxyProtocol)
                        busy = false
                        if error.isEmpty { dismiss() }
                    }
                }
                .keyboardShortcut(.defaultAction)
                .disabled(busy || !wrong.isEmpty)
            }
            .padding(16)
        }
        .frame(width: 560, height: 520)
        .interactiveDismissDisabled(busy)
    }

    private var modeNote: String {
        switch mode {
        case "relayed": "Relayed: traffic goes through a mole server. It works from anywhere, and neither side learns the other's address."
        case "direct": "Direct: the two sides connect to each other, and fall back to relayed when they cannot. Each side's address is shown to the other."
        default: "The tower chooses: relayed, where traffic goes through a mole server, unless the tower has that turned off."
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

