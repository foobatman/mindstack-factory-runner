// The Factory Runner window and its menu bar item. They hold no logic: they run the factory-runner
// program that is in the app, show what it says and pass on what is typed. What the
// program says is described in cmd/factory-runner/app.go.
import Combine
import ServiceManagement
import SwiftUI

/// One line from "factory-runner app setup", "app login" or "app address".
struct Message: Decodable {
    var step, state, ask, text, open, problem: String?
    var finished: Bool?
}

/// What "factory-runner app status" prints.
struct Status: Decodable {
    var version: String
    var needs_setup, running, background, turn_on, enrolled, signin_refused: Bool
    var control_plane, person, runner_id, approval_code: String?
    var lines: [String]
}

/// What "factory-runner app update" prints.
struct Update: Decodable {
    var newest: String
    var newer: Bool
    var path: String?
}

let installerID = "com.apple.installer"

let steps = [
    ("connect", "Connect to your team"),
    ("image", "Prepare the virtual machine (about 5 minutes)"),
    ("signin", "Sign in to Claude"),
    ("checks", "Check that tasks cannot reach your files"),
    ("background", "Keep the runner on"),
]

@MainActor
final class Model: ObservableObject {
    enum Page { case loading, setup, status }
    /// What the setup page is for.
    enum Job { case setup, connect, signIn, address }

    @Published var page = Page.loading
    @Published var status: Status?
    @Published var states: [String: String] = [:]
    @Published var ask: Message?
    @Published var address: URL?
    @Published var problem: String?
    @Published var failure: String? // of a button; the next status must not hide it
    @Published var notice: String? // that something worked
    @Published var job = Job.setup
    @Published var settingUp = false
    @Published var busy = false
    @Published var doing: String? // while the runner starts or stops

    @Published var update: Update?
    @Published var pinned = UserDefaults.standard.bool(forKey: "menuBar")
    /// The window is open. Setup starts only then, not when the Mac starts.
    var visible = false

    private var setup: Process?
    private var input: FileHandle?
    private var output = Data()
    private var awake: NSObjectProtocol?

    private func program(_ arguments: [String]) -> Process {
        let p = Process()
        p.executableURL = Bundle.main.url(forAuxiliaryExecutable: "factory-runner")
        p.arguments = arguments
        p.standardError = FileHandle.nullDevice
        return p
    }

    /// Runs a short command and returns what it printed, or nil if it failed.
    private func run(_ arguments: String...) async -> Data? {
        let p = program(arguments), out = Pipe()
        p.standardInput = FileHandle.nullDevice
        p.standardOutput = out
        return await Task.detached {
            do { try p.run() } catch { return nil }
            let data = out.fileHandleForReading.readDataToEndOfFile()
            p.waitUntilExit()
            return p.terminationStatus == 0 ? data : nil
        }.value
    }

    func start() async {
        await refresh()
        if status?.turn_on == true { await background(on: true) } // on by default, or an update was installed
        proceed()
        var checked = Date.distantPast, seen = Date()
        while !Task.isCancelled {
            if Date().timeIntervalSince(checked) > 6 * 3600 {
                // Without internet, as after waking up, it tries again in 10 minutes.
                checked = await findUpdate() ? Date() : Date().addingTimeInterval(-6 * 3600 + 600)
            }
            try? await Task.sleep(for: .seconds(5))
            // With only the menu bar item to keep up to date, less often is enough.
            if !settingUp && !busy && Date().timeIntervalSince(seen) > (visible ? 4 : 29) {
                await refresh()
                seen = Date()
            }
        }
    }

    /// Shows the page that fits, once the status is known.
    private func proceed() {
        guard page == .loading, status != nil || problem != nil else { return }
        if status?.needs_setup != true { page = .status } else if visible { setUp() }
    }

    func windowOpened() {
        visible = true
        Task {
            if status != nil && !settingUp { await refresh() }
            proceed()
        }
    }

    /// Ends a setup that is going on: its program ends when its input does.
    func windowClosed() {
        (visible, notice) = (false, nil)
        guard settingUp else { return }
        finishSetup()
        page = .loading
    }

    func refresh() async {
        if let data = await run("app", "status"), let s = try? JSONDecoder().decode(Status.self, from: data) {
            if s.signin_refused && status?.signin_refused == false { notice = nil } // it may say the opposite
            status = s
            problem = nil
        } else {
            problem = "The runner's status could not be read. Try installing the app again."
        }
    }

    func background(on: Bool) async {
        notice = nil
        (busy, failure, doing) = (true, nil, on ? "Starting the runner…" : "Stopping the runner…")
        // Stopping takes up to 90 seconds, for the microVMs to shut down.
        let worked = await (on ? run("background", "on") : run("app", "stop")) != nil
        await refresh()
        for _ in 0..<10 where on && worked && status?.running == false {
            try? await Task.sleep(for: .seconds(1))
            await refresh()
        }
        if !worked { failure = "The runner could not be \(on ? "started" : "stopped"). Try again." }
        (busy, doing) = (false, nil)
    }

    /// Shows the app in the menu bar, also after the next login, or stops that.
    func pin(_ on: Bool) {
        failure = nil
        do {
            if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
        } catch {
            // The item still works now, so only what is missing is said.
            if on { failure = "It is in the menu bar now, but macOS did not let it open at login. You can add it in System Settings > General > Login Items." }
        }
        pinned = on
        UserDefaults.standard.set(on, forKey: "menuBar")
    }

    /// Looks for a newer version. Returns whether that worked.
    private func findUpdate() async -> Bool {
        guard let data = await run("app", "update", "-check"), let u = try? JSONDecoder().decode(Update.self, from: data) else { return false }
        update = u
        if u.newer { notice = nil } // it may say that there is none
        return true
    }

    /// The same, for a person who asked and waits for an answer.
    func checkForUpdates() async {
        (busy, failure, notice) = (true, nil, nil)
        let worked = await findUpdate()
        busy = false
        if !worked {
            failure = "The app could not look for updates. Check the internet connection and try again."
        } else if update?.newer == true {
            notice = "\(update?.newest ?? "A new version") is available."
        } else {
            notice = "You have the newest version."
        }
    }

    /// Fetches the newest installer and opens it. Returns whether that worked.
    func upgrade() async -> Bool {
        (busy, failure, notice) = (true, nil, nil)
        defer { busy = false }
        if let data = await run("app", "update"), let u = try? JSONDecoder().decode(Update.self, from: data), let path = u.path,
           NSWorkspace.shared.open(URL(fileURLWithPath: path)) {
            update = u
            return true
        }
        failure = "The new version could not be downloaded. Check the internet connection and try again."
        return false
    }

    func setUp(_ job: Job = .setup) {
        guard !settingUp else { return }
        (self.job, notice) = (job, nil)
        (page, states, ask, address, problem, failure, output) = (.setup, [:], nil, nil, nil, nil, Data())
        let arguments = switch job {
        case .setup: ["app", "setup"]
        case .connect: ["app", "setup", "-connect"]
        case .signIn: ["app", "login"]
        case .address: ["app", "address"]
        }
        let p = program(arguments), inPipe = Pipe(), outPipe = Pipe()
        p.standardInput = inPipe
        p.standardOutput = outPipe
        (setup, input) = (p, inPipe.fileHandleForWriting)
        settingUp = true
        awake = ProcessInfo.processInfo.beginActivity(options: [.userInitiated, .idleSystemSleepDisabled], reason: "Setting up")
        // Reads to the end on one thread, so that the lines stay in order and the end comes last.
        Thread.detachNewThread { [weak self] in
            do { try p.run() } catch {
                DispatchQueue.main.async { self?.ended(p) }
                return
            }
            while true {
                let data = outPipe.fileHandleForReading.availableData
                if data.isEmpty { break }
                DispatchQueue.main.async { self?.received(data, from: p) }
            }
            p.waitUntilExit()
            DispatchQueue.main.async { self?.ended(p) }
        }
    }

    /// Leaves connecting or signing in again. The runner goes on as before.
    func back() {
        finishSetup()
        (page, problem) = (.status, nil)
    }

    private func received(_ data: Data, from p: Process) {
        guard p === setup else { return } // the window was closed meanwhile
        output.append(data)
        while let end = output.firstIndex(of: 0x0A) {
            let line = output[output.startIndex..<end]
            if let m = try? JSONDecoder().decode(Message.self, from: line) { show(m) }
            output = Data(output[output.index(after: end)...])
        }
    }

    private func show(_ m: Message) {
        if let step = m.step { states[step] = m.state }
        if m.ask != nil { ask = m }
        if let text = m.problem { (problem, ask) = (text, nil) }
        if let text = m.open, let url = URL(string: text) {
            address = url
            NSWorkspace.shared.open(url)
        }
        if m.finished == true {
            page = .status
            notice = m.text
            if job == .signIn {
                status?.signin_refused = false // the next refresh is a moment away
                notice = "You are signed in to Claude again. Tasks that failed go on when you send them a message."
            }
        }
    }

    private func ended(_ p: Process) {
        guard p === setup else { return }
        finishSetup()
        if page == .setup && problem == nil { problem = stopped }
        Task { if page == .status { await refresh() } }
    }

    private var stopped: String {
        switch job {
        case .setup, .connect: "Setup stopped before it was finished."
        case .signIn: "Signing in stopped before it was finished."
        case .address: "This stopped before it was finished."
        }
    }

    private func finishSetup() {
        try? input?.close()
        (setup, input, ask, settingUp) = (nil, nil, nil, false)
        if let awake { ProcessInfo.processInfo.endActivity(awake) }
        awake = nil
    }

    func answer(_ text: String) {
        (ask, problem) = (nil, nil)
        let line = text.split(whereSeparator: \.isNewline).joined(separator: " ") + "\n"
        try? input?.write(contentsOf: Data(line.utf8))
    }
}

extension Status {
    /// The code to authorise this runner with, while it waits for that.
    var code: String? { running ? approval_code : nil }
    var title: String { code != nil ? "Waiting for authorisation" : running ? "The runner is on" : background ? "The runner is starting" : "The runner is off" }
    var on: Bool { running || background }
    /// What the button does, and its icon.
    var action: String { on ? "Stop" : "Start" }
    var symbol: String { on ? "stop.fill" : "play.fill" }
}

struct Header: View {
    var title: String

    var body: some View {
        HStack(spacing: 12) {
            Image(nsImage: NSApp.applicationIconImage).resizable().frame(width: 48, height: 48)
            Text(title).font(.title2.bold())
        }
    }
}

struct SetupView: View {
    @ObservedObject var model: Model
    @State private var typed = ""
    // Kept while setup goes on, so that a mistake in one does not cost the others.
    @State private var address = ""
    @State private var key = ""
    @State private var code = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Header(title: title)
            ForEach(shown, id: \.0) { name, title in
                HStack(spacing: 10) {
                    icon(model.states[name]).frame(width: 18, height: 18)
                    Text(title).foregroundStyle(model.states[name] == nil ? .secondary : .primary)
                }
            }
            if !shown.isEmpty { Divider() }
            if let problem = model.problem {
                Text(problem).foregroundStyle(.red).textSelection(.enabled)
                if !model.settingUp {
                    Button("Try again") { model.setUp(model.job) }.keyboardShortcut(.defaultAction)
                }
            }
            question
            if model.job == .address && model.settingUp && model.ask == nil { ProgressView().controlSize(.small) }
            if model.job != .setup { Button("Back") { model.back() } }
            Spacer(minLength: 0)
        }
    }

    private var title: String {
        switch model.job {
        case .setup, .connect: "Set up the factory runner"
        case .signIn: "Sign in to Claude again"
        case .address: "Change the control plane"
        }
    }

    /// The steps to tick off. Changing the address has only one.
    private var shown: [(String, String)] {
        switch model.job {
        case .setup, .connect: steps
        case .signIn: steps.filter { $0.0 == "signin" }
        case .address: []
        }
    }

    @ViewBuilder private func icon(_ state: String?) -> some View {
        switch state {
        case "done": Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
        case "running" where model.settingUp && model.ask == nil: ProgressView().controlSize(.small)
        case "running": Image(systemName: "arrow.right.circle.fill").foregroundStyle(.tint)
        default: Image(systemName: "circle").foregroundStyle(.secondary)
        }
    }

    @ViewBuilder private var question: some View {
        switch model.ask?.ask {
        case "connect":
            if let why = model.ask?.text { Text(why).fixedSize(horizontal: false, vertical: true).textSelection(.enabled) }
            Text("Copy these from the Connect page of the Mindstack factory. The code works for 10 minutes. If you got a command instead, paste all of it into Address.")
                .fixedSize(horizontal: false, vertical: true)
            Grid(alignment: .leadingFirstTextBaseline, horizontalSpacing: 12, verticalSpacing: 8) {
                field("Address", "https://…", $address)
                field("Key", "43 characters", $key)
                field("Code", "XXXX-XXXX-XXXX-XXXX", $code)
            }
            Button("Continue", action: connect).keyboardShortcut(.defaultAction)
                .disabled((address + key + code).trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        case "address":
            if let now = model.ask?.text {
                Text("This Mac uses \(now). If your control plane has a new address, enter it here. Running tasks go on.")
                    .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
            }
            TextField("New address", text: $address, prompt: Text("https://…"))
                .textFieldStyle(.roundedBorder).autocorrectionDisabled().onSubmit(move)
            Button("Continue", action: move).keyboardShortcut(.defaultAction)
                .disabled(address.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        case "confirm":
            Text(model.ask?.text ?? "").textSelection(.enabled)
            HStack {
                Button("Connect") { model.answer("yes") }.keyboardShortcut(.defaultAction)
                Button("Cancel") { model.answer("no") }.keyboardShortcut(.cancelAction)
            }
        case "code":
            Text("Sign in to Claude in your browser. It then shows a code: copy it and paste it here.")
            entry("Code", lines: 2)
            if let address = model.address { Link("Open the page again", destination: address) }
        default:
            EmptyView()
        }
    }

    private func entry(_ prompt: String, lines: Int) -> some View {
        VStack(alignment: .leading) {
            TextField(prompt, text: $typed, axis: .vertical).lineLimit(lines, reservesSpace: true)
                .textFieldStyle(.roundedBorder).onSubmit(send)
            Button("Continue", action: send).keyboardShortcut(.defaultAction)
                .disabled(typed.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        }
    }

    private func field(_ name: String, _ prompt: String, _ text: Binding<String>) -> some View {
        GridRow {
            Text(name).foregroundStyle(.secondary)
            TextField(name, text: text, prompt: Text(prompt)).labelsHidden()
                .textFieldStyle(.roundedBorder).autocorrectionDisabled().onSubmit(connect)
        }
    }

    /// Passes the three on as they are. The program checks them, and also takes the whole
    /// command in one of them.
    private func connect() {
        guard model.ask?.ask == "connect", let line = try? JSONEncoder().encode(["address": address, "key": key, "code": code]) else { return }
        model.answer(String(decoding: line, as: UTF8.self))
    }

    private func move() {
        guard model.ask?.ask == "address", !address.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        model.answer(address)
    }

    private func send() {
        guard !typed.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        model.answer(typed)
        typed = ""
    }
}

struct StatusView: View {
    @ObservedObject var model: Model
    @State private var copied = false

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let s = model.status {
                HStack {
                    Header(title: model.doing ?? s.title)
                    if model.doing == nil {
                        Image(systemName: s.code != nil ? "hourglass.circle.fill" : s.running ? "checkmark.circle.fill" : "pause.circle.fill")
                            .foregroundStyle(s.running && s.code == nil ? .green : .orange).font(.title2)
                    }
                }
                if model.doing != nil {
                    Text("This can take up to 90 seconds.").foregroundStyle(.secondary)
                } else if s.on && s.signin_refused {
                    EmptyView() // the window has no room for it, and there are more urgent things to read
                } else if s.on {
                    Text("It stays on when you close this window, and starts again when you log in to this Mac.").foregroundStyle(.secondary)
                } else {
                    Text("It stays off, also after you log in again, until you start it.").foregroundStyle(.secondary)
                }
                if let code = s.code { authorise(code) }
                if s.running || s.control_plane != nil { connection(s) }
                if s.signin_refused {
                    Label("Claude no longer accepts this Mac's sign-in. Tasks fail until you sign in again.", systemImage: "exclamationmark.triangle.fill")
                        .foregroundStyle(.red)
                    Button("Sign in to Claude…") { model.setUp(.signIn) }.keyboardShortcut(.defaultAction).disabled(model.busy)
                }
                if !s.enrolled {
                    Text("This Mac is not connected to a team.")
                    Button("Connect…") { model.setUp(.connect) }.disabled(model.busy)
                }
            }
            if let problem = model.problem { Text(problem).foregroundStyle(.red).textSelection(.enabled) }
            if let notice = model.notice { Text(notice).foregroundStyle(.green) }
            if let failure = model.failure { Text(failure).foregroundStyle(.red) }
            Spacer(minLength: 0)
            Text("For everything else, open Terminal and run `factory runner help`").font(.callout).foregroundStyle(.secondary).textSelection(.enabled)
            Toggle("Show in the menu bar", isOn: Binding(get: { model.pinned }, set: { model.pin($0) }))
            Divider()
            HStack {
                if let s = model.status {
                    Button { Task { await model.background(on: !s.on) } } label: { Label(s.action, systemImage: s.symbol) }
                        .disabled(model.busy)
                    if model.busy { ProgressView().controlSize(.small) }
                    if !s.signin_refused { // otherwise there is a button above
                        Button("Sign in to Claude…") { model.setUp(.signIn) }.disabled(model.busy)
                            .help("Sign in to Claude again, for example with another account")
                    }
                    Spacer()
                    if let u = model.update, u.newer {
                        Button("Update to \(u.newest)…") { Task { _ = await model.upgrade() } }.disabled(model.busy)
                    } else {
                        Text(s.version).foregroundStyle(.secondary)
                        Button("Check for updates") { Task { await model.checkForUpdates() } }.disabled(model.busy)
                    }
                }
            }
        }
    }
}

extension StatusView {
    /// The code in a box of its own, since it is what the person has to act on.
    private func authorise(_ code: String) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("Type your authorisation code in the Mindstack factory Connect page, to authorise this runner in the control plane. Don't share it with anybody.")
                .fixedSize(horizontal: false, vertical: true)
            HStack {
                Text(code).font(.system(.title, design: .monospaced).weight(.semibold)).textSelection(.enabled)
                    .accessibilityLabel("Authorisation code \(code)")
                Spacer()
                Button {
                    NSPasteboard.general.clearContents()
                    copied = NSPasteboard.general.setString(code, forType: .string)
                    Task {
                        try? await Task.sleep(for: .seconds(2))
                        copied = false
                    }
                } label: { Label(copied ? "Copied" : "Copy", systemImage: copied ? "checkmark" : "doc.on.doc") }
            }
        }
        .padding(14)
        .background(Color.accentColor.opacity(0.12), in: RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(Color.accentColor.opacity(0.4)))
    }

    /// Which control plane this is, and how the link to it is doing.
    private func connection(_ s: Status) -> some View {
        Grid(alignment: .leadingFirstTextBaseline, horizontalSpacing: 16, verticalSpacing: 8) {
            if let address = s.control_plane {
                GridRow {
                    Text("Control plane").foregroundStyle(.secondary)
                    HStack(alignment: .firstTextBaseline) {
                        Text(address).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
                        Spacer()
                        Button("Change…") { model.setUp(.address) }.controlSize(.small).disabled(model.busy)
                            .help("Use another address, or another control plane")
                    }
                }
            }
            detail("Person", s.person)
            detail("Runner", s.runner_id)
            // While the runner is off, they are advice for the terminal.
            detail("Connection", s.lines.isEmpty || !s.running ? nil : s.lines.map { $0.prefix(1).uppercased() + $0.dropFirst() }.joined(separator: "\n"))
        }
    }

    @ViewBuilder private func detail(_ name: String, _ value: String?) -> some View {
        if let value {
            GridRow {
                Text(name).foregroundStyle(.secondary)
                Text(value).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
    }
}

struct RootView: View {
    @ObservedObject var model: Model

    var body: some View {
        Group {
            switch model.page {
            case .loading: ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            case .setup: SetupView(model: model)
            case .status: StatusView(model: model)
            }
        }
        .padding(24)
        .frame(width: 520, height: 530)
    }
}

/// The window and the menu bar item. They are made with AppKit, because a SwiftUI window
/// always opens with the app, also at login.
@MainActor
final class Delegate: NSObject, NSApplicationDelegate, NSWindowDelegate, NSMenuDelegate {
    private let model = Model()
    private var window: NSWindow?
    private var item: NSStatusItem?
    private var watching: Set<AnyCancellable> = []
    private var installer: AnyCancellable?
    private var waiting = false

    func applicationWillFinishLaunching(_ notification: Notification) {
        waiting = openedByInstaller()
        if waiting { NSApp.setActivationPolicy(.accessory) } // no icon in the Dock yet
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.mainMenu = mainMenu()
        model.$pinned.sink { [weak self] in self?.showItem($0) }.store(in: &watching)
        model.$status.sink { [weak self] in self?.item?.button?.appearsDisabled = !($0?.running ?? false) }.store(in: &watching)
        model.$update.sink { [weak self] in self?.showLogo(update: $0?.newer == true) }.store(in: &watching)
        if waiting { showWindowAfterInstaller() } else if !(model.pinned && openedAtLogin()) { showWindow() }
        Task { await model.start() }
    }

    /// Whether the installer opened the app and is still there. A window would then only be in
    /// its way, and when it is closed, macOS would bring what was used before it over ours.
    private func openedByInstaller() -> Bool {
        CommandLine.arguments.contains("--after-install") && !NSRunningApplication.runningApplications(withBundleIdentifier: installerID).isEmpty
    }

    /// Shows the window when the installer is closed. Opening the app shows it earlier.
    private func showWindowAfterInstaller() {
        installer = NSWorkspace.shared.notificationCenter.publisher(for: NSWorkspace.didTerminateApplicationNotification)
            .filter { ($0.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication)?.bundleIdentifier == installerID }
            .first()
            .delay(for: .seconds(0.3), scheduler: DispatchQueue.main) // after macOS has switched
            .sink { [weak self] _ in
                guard let self, self.window == nil else { return }
                self.showWindow()
                self.window?.orderFrontRegardless() // macOS may refuse to activate the app
            }
        if !openedByInstaller() { showWindow() } // it was closed just before this
    }

    /// Reads from the event that opened the app whether macOS did so at login.
    private func openedAtLogin() -> Bool {
        let openApplication: AEEventID = 0x6F61_7070 // 'oapp'
        let propertyData: AEKeyword = 0x7072_6474 // 'prdt'
        let asLoginItem: OSType = 0x6C67_6974 // 'lgit'
        guard let event = NSAppleEventManager.shared().currentAppleEvent, event.eventID == openApplication else { return false }
        return event.paramDescriptor(forKeyword: propertyData)?.enumCodeValue == asLoginItem
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { !model.pinned }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        showWindow()
        return false
    }

    @objc private func showWindow() {
        if window == nil {
            let w = NSWindow(contentViewController: NSHostingController(rootView: RootView(model: model)))
            w.title = "Factory Runner"
            w.styleMask = [.titled, .closable, .miniaturizable]
            w.isReleasedWhenClosed = false
            w.delegate = self
            w.setContentSize(NSSize(width: 520, height: 530)) // SwiftUI sets it only later, off-centre
            w.center()
            window = w
        }
        NSApp.setActivationPolicy(.regular)
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        model.windowOpened()
    }

    func windowWillClose(_ notification: Notification) {
        model.windowClosed()
        if model.pinned { NSApp.setActivationPolicy(.accessory) } // no icon in the Dock
    }

    // The menu bar item.

    private func showItem(_ pinned: Bool) {
        guard pinned != (item != nil) else { return }
        if let item, !pinned {
            NSStatusBar.system.removeStatusItem(item)
            self.item = nil
            return
        }
        let new = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        new.button?.appearsDisabled = !(model.status?.running ?? false)
        new.menu = NSMenu()
        new.menu?.autoenablesItems = false
        new.menu?.delegate = self
        item = new
        showLogo(update: model.update?.newer == true)
    }

    private func showLogo(update: Bool) {
        item?.button?.image = logo(update: update)
        item?.button?.toolTip = update ? "Factory Runner: update available" : "Factory Runner"
    }

    /// The M of the logo, from icon.svg, in the colour of the menu bar. With update, an
    /// arrow in a circle is beside it.
    private func logo(update: Bool) -> NSImage {
        let image = NSImage(size: NSSize(width: update ? 32 : 18, height: 18), flipped: true) { _ in
            if update {
                NSImage(systemSymbolName: "arrow.down.circle.fill", accessibilityDescription: nil)?
                    .draw(in: NSRect(x: 20, y: 3, width: 12, height: 12), from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
            }
            let line = NSBezierPath(), scale = 0.8
            for (i, p) in [(8, 23), (8, 9), (16, 18), (24, 9), (24, 23)].enumerated() {
                let point = NSPoint(x: 9 + Double(p.0 - 16) * scale, y: 9 + Double(p.1 - 16) * scale)
                if i == 0 { line.move(to: point) } else { line.line(to: point) }
            }
            (line.lineWidth, line.lineCapStyle, line.lineJoinStyle) = (2.2, .round, .round)
            NSColor.black.setStroke()
            line.stroke()
            return true
        }
        image.isTemplate = true
        image.accessibilityDescription = update ? "Factory Runner, update available" : "Factory Runner"
        return image
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        func add(_ title: String, _ action: Selector?, symbol: String? = nil) {
            let entry = NSMenuItem(title: title, action: action, keyEquivalent: "")
            (entry.target, entry.isEnabled) = (self, action != nil && !((model.busy || model.settingUp) && action != #selector(showWindow)))
            entry.image = symbol.flatMap { NSImage(systemSymbolName: $0, accessibilityDescription: nil) }
            menu.addItem(entry)
        }
        let s = model.status
        add(model.doing ?? (s?.needs_setup == true ? "Setup is not finished" : s?.title ?? "Looking…"), nil)
        if let s, !s.needs_setup || s.on { add(s.action, #selector(startOrStop), symbol: s.symbol) }
        if let s, !s.needs_setup {
            if s.signin_refused {
                add("Claude Sign-In Refused: Sign In Again…", #selector(signIn), symbol: "exclamationmark.triangle.fill")
            } else {
                add("Sign In to Claude Again…", #selector(signIn))
            }
        }
        menu.addItem(.separator())
        if let u = model.update, u.newer {
            add("Update Available: Install \(u.newest)…", #selector(upgrade), symbol: "arrow.down.circle.fill")
        } else if s?.needs_setup == false { // the setup page has no place for the answer
            add("Check for Updates…", #selector(checkForUpdates))
        }
        if let s { add("Version \(s.version)", nil) }
        menu.addItem(.separator())
        add("Open Factory Runner…", #selector(showWindow))
        add("Remove from the Menu Bar", #selector(unpin))
    }

    @objc private func startOrStop() {
        guard let s = model.status else { return }
        Task {
            await model.background(on: !s.on)
            if model.failure != nil { showWindow() }
        }
    }

    @objc private func signIn() {
        showWindow()
        model.setUp(.signIn)
    }

    /// The window shows the answer, because the menu has closed by then.
    @objc private func checkForUpdates() {
        showWindow()
        Task { await model.checkForUpdates() }
    }

    @objc private func upgrade() {
        Task { if await !model.upgrade() { showWindow() } }
    }

    @objc private func unpin() {
        model.pin(false)
        if window?.isVisible != true && window?.isMiniaturized != true { NSApp.terminate(nil) } // the runner itself stays on
    }

    /// Without an Edit menu, Command-V does nothing.
    private func mainMenu() -> NSMenu {
        let app = NSMenu(), edit = NSMenu(title: "Edit"), bar = NSMenu()
        app.addItem(withTitle: "Close Window", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        app.addItem(withTitle: "Quit Factory Runner", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        edit.addItem(withTitle: "Undo", action: Selector(("undo:")), keyEquivalent: "z")
        edit.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        for menu in [app, edit] {
            let entry = NSMenuItem()
            entry.submenu = menu
            bar.addItem(entry)
        }
        return bar
    }
}

@main
enum FactoryRunnerApp {
    @MainActor static func main() {
        signal(SIGPIPE, SIG_IGN) // typing at a program that just ended
        let delegate = Delegate()
        NSApplication.shared.delegate = delegate
        withExtendedLifetime(delegate) { NSApplication.shared.run() }
    }
}
