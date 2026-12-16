import SwiftUI

@main
struct MoleApp: App {
    @NSApplicationDelegateAdaptor private var delegate: AppDelegate
    @State private var mole = Mole.shared

    init() {
        // Signed in, the daemon starts with the app; signed out, it says so and waits.
        Task { @MainActor in await Mole.shared.refresh() }
        Task { @MainActor in await Mole.shared.watchForUpdates() }
    }

    var body: some Scene {
        MenuBarExtra {
            MenuPanel().environment(mole)
        } label: {
            // The label is there from launch on: it opens the dashboard once the launch is known.
            LaunchLabel(lit: mole.daemon == .running)
        }
        .menuBarExtraStyle(.window)

        // The app's window, opened with a launch the person made; the menu bar keeps it running once it is closed.
        Window("mole", id: DashboardView.windowID) {
            DashboardView().environment(mole)
        }
        .defaultLaunchBehavior(.suppressed)

        // The first launch walks through signing in, once.
        Window("Welcome to mole", id: Setup.windowID) {
            SetupView().environment(mole)
        }
        .windowStyle(.hiddenTitleBar)
        .windowResizability(.contentSize)
        .defaultLaunchBehavior(Setup.done ? .suppressed : .presented)

        Settings {
            SettingsView().environment(mole)
        }
    }
}

final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        // macOS marks the open event of a login item's launch.
        let event = NSAppleEventManager.shared().currentAppleEvent
        Launch.atLogin = event?.eventID == kAEOpenApplication
            && event?.paramDescriptor(forKeyword: keyAEPropData)?.enumCodeValue == keyAELaunchedAsLogInItem
        Launch.settle()
    }

    func applicationWillTerminate(_ notification: Notification) {
        MainActor.assumeIsolated { Mole.shared.stopAndWait() }
    }
}

/// The dashboard opens with a launch the person made, once the setup is behind them; not at login,
/// where the menu bar is enough. Which comes first, the launch's event or the menu bar's label, varies.
@MainActor enum Launch {
    static var atLogin: Bool?
    static var openDashboard: (() -> Void)?
    static var labelSeen = false

    static func settle() {
        guard let atLogin, let open = openDashboard else { return }
        openDashboard = nil
        if !atLogin, Setup.done { open() }
    }
}

/// The menu bar's mole, which hands the launch a way to open the dashboard.
private struct LaunchLabel: View {
    let lit: Bool
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Image.mole(filled: lit)
            .accessibilityLabel("mole")
            .onAppear {
                // Once: the label appears again as the menu bar redraws.
                guard !Launch.labelSeen else { return }
                Launch.labelSeen = true
                Launch.openDashboard = { openWindow(id: DashboardView.windowID) }
                Launch.settle()
            }
    }
}
