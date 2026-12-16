import ServiceManagement
import SwiftUI

/// ⌘, : macOS's own settings window, as System Settings draws it: a tab per part in the toolbar, each a
/// grouped form of sections. How the daemon is doing day to day is the dashboard's.
struct SettingsView: View {
    @AppStorage(SettingsTab.key) private var tab = SettingsTab.account

    var body: some View {
        TabView(selection: $tab) {
            Tab("Account", systemImage: "person.crop.circle", value: .account) { AccountSettings() }
            Tab("General", systemImage: "gearshape", value: .general) { GeneralSettings() }
            Tab("Tunnels", systemImage: "arrow.left.arrow.right", value: .tunnels) { TunnelSettings() }
        }
        .frame(width: 620)
        // Open with the setup or the dashboard, it keeps the app in the Dock after they close: until it closes too.
        .onDisappear { leaveDock() }
    }
}

/// The Settings window's tabs, kept as the one last open.
enum SettingsTab: String {
    case account, general, tunnels
    static let key = "settings.tab"
}

// MARK: - Account

struct AccountSettings: View {
    @Environment(Mole.self) private var mole
    @Environment(\.openWindow) private var openWindow
    @State private var askingSignOut = false
    @State private var askingRemove = false
    @State private var askingName = false
    @State private var newName = ""
    @State private var removeError: String?

    var body: some View {
        Form {
            Section {
                HStack(spacing: 14) {
                    Badge(mole: mole, size: 44)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(mole.identity == nil ? "This Mac" : mole.towerHost).font(.headline)
                        Text(mole.title).foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button(mole.serving ? "Stop" : "Start") { mole.serving.toggle() }
                        .disabled(mole.signedOut)
                }
                .padding(.vertical, 4)
            } footer: {
                if !mole.problem.isEmpty {
                    Text(mole.problem).foregroundStyle(.red).textSelection(.enabled)
                }
            }
            Section {
                LabeledContent("Address") { Text(mole.identity?.tower ?? mole.title).textSelection(.enabled) }
                if !mole.person.isEmpty { LabeledContent("Signed in as", value: mole.person) }
                if let project = mole.identity?.inputs?["project"], !project.isEmpty { LabeledContent("Project", value: project) }
                LabeledContent("Status") { StatusDot(on: mole.daemon == .running, text: mole.title, tint: mole.tint) }
            } header: {
                Text("Tower")
            } footer: {
                HStack {
                    Spacer()
                    if mole.signedOut {
                        Button("Sign In…") {
                            Setup.done = false
                            openWindow(id: Setup.windowID)
                        }
                    } else {
                        if mole.console != nil { Button("Open Console") { mole.openConsole() } }
                        Button("Rename This Mac…") { askingName = true }
                        Button("Remove This Mac…", role: .destructive) { askingRemove = true }
                        Button("Sign Out…") { askingSignOut = true }
                    }
                }
            }
        }
        .formStyle(.grouped)
        .frame(minHeight: 380)
        .confirmationDialog("Sign this Mac out?", isPresented: $askingSignOut) {
            Button("Sign Out", role: .destructive) { Task { await mole.signOut() } }
        } message: {
            Text("Its tunnels stop being served until it is signed in again.")
        }
        .confirmationDialog("Remove this Mac from your account?", isPresented: $askingRemove) {
            Button("Remove and Sign Out", role: .destructive) {
                Task { removeError = await mole.removeThisMac() }
            }
        } message: {
            Text("This Mac and its tunnels are deleted from the tower. This cannot be undone.")
        }
        .alert("Rename This Mac", isPresented: $askingName) {
            TextField("Name", text: $newName)
            Button("Rename") { Task { removeError = await mole.rename(newName) } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("The name other machines and the dashboard show for this Mac. Leave it empty to use this Mac's own name.")
        }
        .alert("That did not work", isPresented: .constant(removeError != nil)) {
            Button("OK") { removeError = nil }
        } message: {
            Text(removeError ?? "")
        }
    }
}

// MARK: - General

struct GeneralSettings: View {
    @Environment(Mole.self) private var mole

    var body: some View {
        @Bindable var mole = mole
        Form {
            Section {
                OpenAtLoginToggle()
                Toggle(isOn: $mole.serving) {
                    Text("Serve this Mac's tunnels")
                    Text("Runs while mole is open and this Mac is signed in.")
                }
                .disabled(mole.signedOut)
                Toggle(isOn: $mole.reporting) {
                    Text("Report peer-to-peer usage to the tower")
                    Text("Sends byte and connection counts per tunnel, never what was sent. Relayed traffic is counted by the tower's servers either way.")
                }
            }
            Section {
                LabeledContent("Version") {
                    Text(Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "—").textSelection(.enabled)
                }
                Toggle("Check for updates automatically", isOn: $mole.checksForUpdates)
                LabeledContent {
                    if let newer = mole.newerRelease {
                        Button("Download…") { NSWorkspace.shared.open(newer.url) }
                    }
                    Button("Check Now") { Task { await mole.checkForUpdate() } }
                        .disabled(mole.update == .checking)
                } label: {
                    Text("Check for updates")
                    switch mole.update {
                    case .unknown: EmptyView()
                    case .checking: Text("Checking…")
                    case .checked(let found): Text(found.available ? "mole \(found.latest) is available." : "mole is up to date.")
                    case .failed(let why): Text(why).foregroundStyle(.red)
                    }
                }
            }
        }
        .formStyle(.grouped)
        .frame(minHeight: 320)
    }
}

/// Open at login, as macOS keeps it; in Settings and at the end of the setup.
struct OpenAtLoginToggle: View {
    @State private var on = SMAppService.mainApp.status == .enabled
    @State private var problem = ""

    var body: some View {
        Toggle(isOn: $on) {
            Text("Open at login")
            Text(problem.isEmpty ? "So this Mac's tunnels are up whenever you are logged in." : problem)
        }
        .onAppear { on = SMAppService.mainApp.status == .enabled }
        .onChange(of: on) {
            guard on != (SMAppService.mainApp.status == .enabled) else { return }
            do {
                if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
                problem = ""
            } catch {
                problem = error.localizedDescription
                on = SMAppService.mainApp.status == .enabled
            }
        }
    }
}
