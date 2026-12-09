import ServiceManagement
import SwiftUI

/// What the menu bar item opens.
struct Panel: View {
    @Environment(Mole.self) private var mole
    @AppStorage("tower") private var tower = ""
    @State private var problem: String?
    @State private var opensAtLogin = SMAppService.mainApp.status == .enabled

    var body: some View {
        @Bindable var mole = mole
        VStack(alignment: .leading, spacing: 12) {
            Label(status, systemImage: symbol).font(.headline)

            if let identity = mole.identity {
                Text(identity["tower"] ?? "").font(.callout).foregroundStyle(.secondary).textSelection(.enabled)
                Toggle("Serve This Mac's Tunnels", isOn: $mole.serving)
                if !mole.tunnels.isEmpty {
                    Divider()
                    ForEach(mole.tunnels) { tunnel in
                        LabeledContent(tunnel.name, value: tunnel.mode)
                    }
                }
            } else {
                TextField("Tower", text: $tower, prompt: Text("https://tower.example.com"))
                    .textFieldStyle(.roundedBorder)
                    .onSubmit(signIn)
                Button("Sign In…", action: signIn).disabled(tower.isEmpty)
                Text("Sign-in continues in Terminal.").font(.caption).foregroundStyle(.secondary)
            }
            if let problem {
                Text(problem).font(.caption).foregroundStyle(.red)
            }

            Divider()
            Toggle("Open at Login", isOn: $opensAtLogin)
                .onChange(of: opensAtLogin) { _, on in
                    do {
                        if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
                    } catch {
                        problem = error.localizedDescription
                    }
                }
            HStack {
                if mole.identity != nil {
                    Button("Sign Out") { Task { await mole.signOut() } }
                }
                Spacer()
                Button("Quit") { NSApp.terminate(nil) }
            }
        }
        .padding()
        .frame(width: 300)
        // While the panel is open it follows a sign-in finishing in Terminal and tunnels added elsewhere.
        .task {
            while !Task.isCancelled {
                await mole.refresh()
                try? await Task.sleep(for: .seconds(5))
            }
        }
    }

    private var status: String {
        guard mole.identity != nil else { return "Signed Out" }
        switch mole.daemon {
        case .running: return "Connected"
        case .stopped: return "Not Serving"
        case .failed(let why): return why
        }
    }

    private var symbol: String {
        guard mole.identity != nil else { return "person.crop.circle.badge.questionmark" }
        switch mole.daemon {
        case .running: return "checkmark.circle.fill"
        case .stopped: return "pause.circle"
        case .failed: return "exclamationmark.triangle.fill"
        }
    }

    private func signIn() {
        do {
            try mole.signIn(tower: tower)
            problem = nil
        } catch {
            problem = error.localizedDescription
        }
    }
}
