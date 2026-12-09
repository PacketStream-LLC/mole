import ServiceManagement
import SwiftUI

/// The first launch's setup: sign in, then open at login. Each step notices by itself when it is
/// done and moves on. After it the app lives in the menu bar and runs the daemon by itself.
enum Setup {
    static let windowID = "setup"
    /// Finished or dismissed: the setup does not open by itself again.
    static var done: Bool {
        get { UserDefaults.standard.bool(forKey: "setup.done") }
        set { UserDefaults.standard.set(newValue, forKey: "setup.done") }
    }

    enum Step: Hashable { case welcome, signIn, finish }

    /// What is left to do: steps already done drop out, so a relaunch picks up where the setup was.
    @MainActor static func steps(_ mole: Mole) -> [Step] {
        var s: [Step] = UserDefaults.standard.bool(forKey: "setup.welcomed") ? [] : [.welcome]
        if mole.signedOut { s.append(.signIn) }
        return s + [.finish]
    }
}

struct SetupView: View {
    @Environment(Mole.self) private var mole
    @Environment(\.dismissWindow) private var dismissWindow
    @Environment(\.openWindow) private var openWindow
    @State private var steps: [Setup.Step] = []
    @State private var at = 0
    @State private var reply = ""

    private var step: Setup.Step { steps.indices.contains(at) ? steps[at] : .finish }

    var body: some View {
        VStack(spacing: 0) {
            // Centred in the window while it fits, scrolled once it does not.
            GeometryReader { g in
                ScrollView {
                    content
                        .padding(.horizontal, 60)
                        .padding(.vertical, 28)
                        .frame(maxWidth: .infinity, minHeight: g.size.height)
                }
                .scrollBounceBehavior(.basedOnSize)
            }
            .transition(.asymmetric(insertion: .move(edge: .trailing).combined(with: .opacity), removal: .move(edge: .leading).combined(with: .opacity)))
            .id(step)
            footer
        }
        .frame(width: 680, height: 600)
        .background(Color(nsColor: .windowBackgroundColor))
        // A window to switch back to: in the Dock and ⌘-Tab while it is open.
        .task {
            await mole.refresh()
            steps = Setup.steps(mole)
            at = 0
            NSApp.setActivationPolicy(.regular)
            NSApp.activate()
        }
        // Closed is dismissed, as Done is: it does not open by itself again.
        .onDisappear {
            Setup.done = true
            mole.cancelSignIn()
            leaveDock()
        }
        .onChange(of: mole.signIns) {
            // Approved in the browser: back in front to carry on.
            NSApp.activate()
            if step == .signIn { advance(after: 0.8) }
        }
        .onChange(of: mole.question) { reply = mole.question?.choices?.first?.value ?? "" }
    }

    // MARK: Steps

    @ViewBuilder private var content: some View {
        switch step {
        case .welcome: welcome
        case .signIn: signIn
        case .finish: finish
        }
    }

    private var welcome: some View {
        VStack(spacing: 22) {
            AppMark(size: 88)
            header("Welcome to mole", "Reach what runs on this Mac from wherever you are allowed to, and keep its tunnels up without thinking about it.", big: true)
            if steps.contains(.signIn) {
                Panel {
                    PanelRow(symbol: "server.rack", title: "Connect to your tower", subtitle: "Sign this Mac in to the tower that keeps your tunnels.") { EmptyView() }
                    PanelDivider()
                    PanelRow(symbol: "power", title: "Open at login", subtitle: "mole starts with this Mac and serves its tunnels from the menu bar.") { EmptyView() }
                }
            }
            hint("Takes a minute. All of it can be changed later in Settings.")
        }
    }

    private var signIn: some View {
        @Bindable var mole = mole
        return VStack(spacing: 22) {
            AppMark(size: 64)
            header("Connect to your tower", "This Mac signs in to your tower, the way the tower asks: here, or in the browser it opens.")
            Panel {
                PanelRow(symbol: "server.rack", title: "Tower", subtitle: "Where you open mole's console.") {
                    TextField("Tower", text: $mole.tower, prompt: Text(verbatim: "tower.example.com"))
                        .textFieldStyle(.roundedBorder).labelsHidden().frame(width: 240)
                        .disabled(mole.signingIn)
                        .onSubmit { if mole.towerURL != nil { mole.signIn() } }
                }
                if !mole.signInError.isEmpty {
                    Label(mole.signInError, systemImage: "exclamationmark.triangle.fill")
                        .font(.caption).foregroundStyle(.red).textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.leading, 52).padding(.trailing, 16).padding(.bottom, 12)
                }
                if let question = mole.question {
                    PanelDivider()
                    PanelRow(symbol: symbol(question), title: question.label, subtitle: question.description) {
                        field(question).frame(width: 240).onSubmit(send)
                    }
                } else if mole.signingIn {
                    PanelDivider()
                    PanelRow(symbol: "hourglass", title: "Waiting for the sign-in", subtitle: "If a browser opened, finish there. This moves on by itself.") {
                        ProgressView().controlSize(.small)
                    }
                }
            }
            if !mole.signingIn {
                Link("Don't have one? Create it at portal.packet.stream", destination: URL(string: "https://portal.packet.stream")!)
                    .font(.caption)
            }
        }
    }

    private var finish: some View {
        VStack(spacing: 22) {
            AppMark(size: 64)
            header("mole is ready", "The menu bar keeps it running, and the dashboard shows what it serves. Settings are under ⌘,.")
            Panel {
                PanelRow(symbol: "power", title: "Open at login", subtitle: "So this Mac's tunnels are up whenever you are logged in.") {
                    OpenAtLoginToggle().labelsHidden().toggleStyle(.switch)
                }
                PanelDivider()
                PanelRow(symbol: "server.rack", title: "Tower", subtitle: mole.detail) {
                    StateLabel(on: !mole.signedOut)
                }
            }
        }
        // Opening at login is the point of the app, so it starts on; the switch is right here to say no.
        .onAppear {
            guard !UserDefaults.standard.bool(forKey: "setup.loginItem") else { return }
            UserDefaults.standard.set(true, forKey: "setup.loginItem")
            try? SMAppService.mainApp.register()
        }
    }

    // MARK: What the CLI asks

    private func symbol(_ q: Mole.Question) -> String {
        switch q.ask {
        case "username": return "person"
        case "password": return "key"
        default: return "list.bullet"
        }
    }

    @ViewBuilder private func field(_ q: Mole.Question) -> some View {
        if let choices = q.choices, !choices.isEmpty {
            Picker(q.label, selection: $reply) {
                ForEach(choices, id: \.self) { Text($0.label ?? $0.value).tag($0.value) }
            }
            .labelsHidden()
        } else if q.secret == true {
            SecureField(q.label, text: $reply).textFieldStyle(.roundedBorder).labelsHidden()
        } else {
            TextField(q.label, text: $reply).textFieldStyle(.roundedBorder).labelsHidden()
        }
    }

    private func send() {
        guard !reply.isEmpty else { return }
        mole.answer(reply)
        reply = ""
    }

    // MARK: Pieces

    private func header(_ title: String, _ text: String, big: Bool = false) -> some View {
        VStack(spacing: 8) {
            Text(title).font(.system(size: big ? 30 : 24, weight: .semibold))
            Text(text).font(.body).foregroundStyle(.secondary)
                .multilineTextAlignment(.center).lineSpacing(2)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: 480)
        }
    }

    private func hint(_ text: String) -> some View {
        Text(text).font(.caption).foregroundStyle(.tertiary).multilineTextAlignment(.center)
    }

    /// Back or not now on the left, where the setup is in the middle, the way on at the right.
    private var footer: some View {
        HStack(spacing: 16) {
            HStack {
                if step == .signIn {
                    Button("Not now") {
                        mole.cancelSignIn()
                        advance()
                    }
                }
            }
            .buttonStyle(.borderless)
            .frame(width: 150, alignment: .leading)
            Spacer()
            dots
            Spacer()
            primary.frame(width: 150, alignment: .trailing)
        }
        .padding(.horizontal, 24)
        .frame(height: 64)
        .background(Color(nsColor: .controlBackgroundColor).opacity(0.7))
        .overlay(alignment: .top) { Rectangle().fill(Color(nsColor: .separatorColor).opacity(0.5)).frame(height: 0.5) }
    }

    @ViewBuilder private var primary: some View {
        switch step {
        case .welcome: cta("Get Started", "arrow.right") { advance() }
        case .signIn:
            if mole.question != nil {
                cta("Continue", "arrow.right", action: send).disabled(reply.isEmpty)
            } else if mole.signingIn {
                cta("Waiting…", nil, busy: true) {}.disabled(true)
            } else {
                cta("Sign In", "arrow.right") { mole.signIn() }.disabled(mole.towerURL == nil)
            }
        case .finish: cta("Done", nil) { close() }
        }
    }

    private func cta(_ title: String, _ symbol: String?, busy: Bool = false, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 6) {
                if busy { ProgressView().controlSize(.mini) }
                Text(title)
                if let symbol { Image(systemName: symbol).font(.caption.weight(.semibold)) }
            }
            .frame(minWidth: 96)
        }
        .buttonStyle(.borderedProminent)
        .controlSize(.large)
        .keyboardShortcut(.defaultAction)
    }

    private var dots: some View {
        HStack(spacing: 7) {
            ForEach(steps.indices, id: \.self) { i in
                Circle().fill(i == at ? AnyShapeStyle(.tint) : AnyShapeStyle(.quaternary)).frame(width: 7, height: 7)
            }
        }
        .animation(.snappy, value: at)
    }

    private func advance(after delay: Double = 0) {
        if step == .welcome { UserDefaults.standard.set(true, forKey: "setup.welcomed") }
        DispatchQueue.main.asyncAfter(deadline: .now() + delay) {
            withAnimation(.smooth) { at = min(at + 1, steps.count - 1) }
        }
    }

    private func close() {
        Setup.done = true
        dismissWindow(id: Setup.windowID)
        openWindow(id: DashboardView.windowID)
    }
}
