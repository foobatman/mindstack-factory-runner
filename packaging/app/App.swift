// The Factory Runner window. It holds no logic: it runs the factory-runner program
// that is in the app, shows what it says and passes on what is typed. What the
// program says is described in cmd/factory-runner/app.go.
import SwiftUI

/// One line from "factory-runner app setup".
struct Message: Decodable {
    var step, state, ask, text, open, problem: String?
    var finished: Bool?
}

/// What "factory-runner app status" prints.
struct Status: Decodable {
    var version: String
    var needs_setup, running, background, restart, enrolled: Bool
    var lines: [String]
}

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

    @Published var page = Page.loading
    @Published var status: Status?
    @Published var states: [String: String] = [:]
    @Published var ask: Message?
    @Published var address: URL?
    @Published var problem: String?
    @Published var failure: String? // of a button; the next status must not hide it
    @Published var settingUp = false
    @Published var busy = false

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
        if status?.restart == true { await background(on: true) } // an update was installed
        if status?.needs_setup ?? false {
            setUp()
        } else {
            page = .status
        }
        while !Task.isCancelled {
            try? await Task.sleep(for: .seconds(5))
            if page == .status && !busy { await refresh() }
        }
    }

    func refresh() async {
        if let data = await run("app", "status"), let s = try? JSONDecoder().decode(Status.self, from: data) {
            status = s
            problem = nil
        } else {
            problem = "The runner's status could not be read. Try installing the app again."
        }
    }

    func background(on: Bool) async {
        (busy, failure) = (true, nil)
        let worked = await run("background", on ? "on" : "off") != nil
        await refresh()
        if !worked { failure = "The runner could not be turned \(on ? "on" : "off"). Try again." }
        busy = false
    }

    func setUp(connect: Bool = false) {
        (page, states, ask, address, problem, failure, output) = (.setup, [:], nil, nil, nil, nil, Data())
        let p = program(["app", "setup"] + (connect ? ["-connect"] : [])), inPipe = Pipe(), outPipe = Pipe()
        p.standardInput = inPipe
        p.standardOutput = outPipe
        input = inPipe.fileHandleForWriting
        settingUp = true
        awake = ProcessInfo.processInfo.beginActivity(options: [.userInitiated, .idleSystemSleepDisabled], reason: "Setting up")
        // Reads to the end on one thread, so that the lines stay in order and the end comes last.
        Thread.detachNewThread { [weak self] in
            do { try p.run() } catch {
                DispatchQueue.main.async { self?.ended() }
                return
            }
            while true {
                let data = outPipe.fileHandleForReading.availableData
                if data.isEmpty { break }
                DispatchQueue.main.async { self?.received(data) }
            }
            p.waitUntilExit()
            DispatchQueue.main.async { self?.ended() }
        }
    }

    /// Leaves "Connect…". The program ends when its input does.
    func back() {
        (page, ask, problem) = (.status, nil, nil)
        try? input?.close()
    }

    private func received(_ data: Data) {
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
        if m.finished == true { page = .status }
    }

    private func ended() {
        (settingUp, ask, input) = (false, nil, nil)
        if let awake { ProcessInfo.processInfo.endActivity(awake) }
        awake = nil
        if page == .setup && problem == nil { problem = "Setup stopped before it was finished." }
        Task { await refreshAfterSetup() }
    }

    private func refreshAfterSetup() async {
        if page == .status { await refresh() }
    }

    func answer(_ text: String) {
        (ask, problem) = (nil, nil)
        let line = text.split(whereSeparator: \.isNewline).joined(separator: " ") + "\n"
        try? input?.write(contentsOf: Data(line.utf8))
    }
}

struct SetupView: View {
    @ObservedObject var model: Model
    @State private var typed = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Set up the factory runner").font(.title2.bold())
            ForEach(steps, id: \.0) { name, title in
                HStack(spacing: 10) {
                    icon(model.states[name]).frame(width: 18, height: 18)
                    Text(title).foregroundStyle(model.states[name] == nil ? .secondary : .primary)
                }
            }
            Divider()
            if let problem = model.problem {
                Text(problem).foregroundStyle(.red).textSelection(.enabled)
                if !model.settingUp {
                    Button("Try again") { model.setUp() }.keyboardShortcut(.defaultAction)
                }
            }
            question
            Spacer(minLength: 0)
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
        case "command":
            Text("Paste the command that you got to connect this Mac. It starts with \"curl\" and works for 10 minutes.")
            entry("curl … XXXX-XXXX-XXXX-XXXX", lines: 4)
            if model.status?.needs_setup == false { Button("Back") { model.back() } }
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

    private func send() {
        guard !typed.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        model.answer(typed)
        typed = ""
    }
}

struct StatusView: View {
    @ObservedObject var model: Model
    private let newest = URL(string: "https://github.com/foobatman/mindstack-factory-runner/releases/latest/download/factory-runner-darwin-arm64.pkg")!

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let s = model.status {
                HStack(spacing: 10) {
                    Image(systemName: s.running ? "checkmark.circle.fill" : "pause.circle.fill")
                        .foregroundStyle(s.running ? .green : .orange).font(.title)
                    Text(s.running ? "The runner is on" : s.background ? "The runner is starting" : "The runner is off").font(.title2.bold())
                }
                if s.background {
                    Text("It stays on when you close this window, and starts again when you log in to this Mac.").foregroundStyle(.secondary)
                } else if s.running {
                    Text("It was started in Terminal, and stops when you close that. Press \"Keep it on\" to have it start by itself from then on.").foregroundStyle(.secondary)
                }
                if s.running { // otherwise they are advice for the terminal
                    ForEach(s.lines, id: \.self) { Text($0).textSelection(.enabled) }
                }
                if !s.enrolled {
                    Text("This Mac is not connected to a team.")
                    Button("Connect…") { model.setUp(connect: true) }
                }
            }
            if let problem = model.problem { Text(problem).foregroundStyle(.red).textSelection(.enabled) }
            if let failure = model.failure { Text(failure).foregroundStyle(.red) }
            Spacer(minLength: 0)
            HStack {
                if let s = model.status {
                    Button(s.background ? "Turn off" : s.running ? "Keep it on" : "Turn on") { Task { await model.background(on: !s.background) } }.disabled(model.busy)
                    if model.busy { ProgressView().controlSize(.small) }
                    Spacer()
                    Text(s.version).foregroundStyle(.secondary)
                    Link("Get the newest version", destination: newest)
                }
            }
        }
    }
}

final class Delegate: NSObject, NSApplicationDelegate {
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
}

@main
struct FactoryRunnerApp: App {
    @NSApplicationDelegateAdaptor(Delegate.self) private var delegate
    @StateObject private var model = Model()

    init() { signal(SIGPIPE, SIG_IGN) } // typing at a program that just ended

    var body: some Scene {
        Window("Factory Runner", id: "main") {
            Group {
                switch model.page {
                case .loading: ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
                case .setup: SetupView(model: model)
                case .status: StatusView(model: model)
                }
            }
            .padding(24)
            .frame(width: 520, height: 460)
            .task { await model.start() }
        }
        .windowResizability(.contentSize)
    }
}
