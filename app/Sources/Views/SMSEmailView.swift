import SwiftUI

private struct MailSettings: Codable {
    var enabled = false
    var host = ""
    var port = 465
    var security = "tls"
    var username = ""
    var from = ""
    var to = ""
    var password: String?
}

private struct MailStatus: Decodable {
    let settings: MailSettings
    let password_saved: Bool
    let pending: Int
    let uncertain: Int
    let last_result: String
}

struct SMSEmailView: View {
    @Environment(\.dismiss) private var dismiss
    @State private var draft = MailSettings()
    @State private var password = ""
    @State private var port = "465"
    @State private var status: MailStatus?
    @State private var busy = false
    @State private var feedback = ""
    @State private var failed = false
    @State private var confirmRetry = false

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("eSIM 短信邮件转发").font(.title2.bold())
            Form {
                Section {
                    Toggle("自动转发新收到的 eSIM 短信", isOn: $draft.enabled)
                    TextField("收件邮箱", text: $draft.to)
                } footer: {
                    Text("DJOneHub 在后台运行时也会转发，邮件包含发件号码、接收时间及完整正文（含验证码）。仅向你填写的邮箱发送。")
                }
                Section("发件账号") {
                    TextField("发件邮箱", text: $draft.from)
                    TextField("SMTP 服务器", text: $draft.host)
                    Picker("连接方式", selection: Binding(get: { draft.security }, set: { mode in
                        draft.security = mode
                        if port == "465" || port == "587" { port = mode == "tls" ? "465" : "587" }
                    })) {
                        Text("TLS").tag("tls")
                        Text("STARTTLS").tag("starttls")
                    }
                    TextField("端口", text: $port)
                    TextField("SMTP 用户名", text: $draft.username)
                    SecureField(status?.password_saved == true ? "授权码（已保存，留空沿用）" : "SMTP 密码或邮箱授权码", text: $password)
                }
                Section("投递状态") {
                    if let status {
                        Text("待发送 \(status.pending) 封，待核对 \(status.uncertain) 封")
                        if !status.last_result.isEmpty { Text(status.last_result).font(.callout) }
                        if status.pending + status.uncertain > 0 {
                            if !draft.enabled || draft.to != status.settings.to {
                                Text("保存后会清除原收件邮箱的待发邮件。").font(.callout)
                            }
                            Button("重试待处理邮件") {
                                if status.uncertain > 0 { confirmRetry = true }
                                else { Task { await retry() } }
                            }
                        }
                    }
                    if !feedback.isEmpty {
                        Text(feedback).foregroundStyle(failed ? Color.red : Color.secondary)
                            .textSelection(.enabled)
                    }
                }
            }
            .formStyle(.grouped)
            .disabled(busy || status == nil)
            HStack {
                Button("发送测试邮件") { Task { await submit(test: true) } }
                    .disabled(status == nil || busy)
                if busy { ProgressView().controlSize(.small) }
                Spacer()
                Button("关闭") { dismiss() }.keyboardShortcut(.cancelAction)
                Button("保存") { Task { await submit(test: false) } }
                    .keyboardShortcut(.defaultAction)
                    .disabled(status == nil || busy)
            }
        }
        .padding(18)
        .frame(width: 510, height: 575)
        .task {
            do {
                let current: MailStatus = try await APIClient().get("api/sms/email")
                status = current
                draft = current.settings
                port = String(current.settings.port)
                while !Task.isCancelled {
                    try await Task.sleep(nanoseconds: 5_000_000_000)
                    if !busy, let latest: MailStatus = try? await APIClient().get("api/sms/email") {
                        status = latest
                    }
                }
            } catch {
                if !Task.isCancelled { show(error.localizedDescription, error: true) }
            }
        }
        .confirmationDialog("重试可能已送达的邮件？", isPresented: $confirmRetry) {
            Button("已核对收件箱，继续重试") { Task { await retry() } }
            Button("取消", role: .cancel) {}
        } message: {
            Text("SMTP 连接在最终确认前中断。若邮件已经到达，重试可能会重复投递。")
        }
    }

    private func submit(test: Bool) async {
        guard !busy else { return }
        guard let number = Int(port), (1...65535).contains(number) else {
            show("端口需为 1 至 65535 的整数", error: true)
            return
        }
        busy = true
        defer { busy = false }
        var request = draft
        request.port = number
        request.password = password.isEmpty ? nil : password
        do {
            status = try await APIClient().send(test ? "api/sms/email/test" : "api/sms/email",
                                               method: test ? "POST" : "PUT", body: request)
            if !test { password = "" }
            show(test ? "SMTP 服务器已接受测试邮件，请查看收件箱。" :
                    (draft.enabled ? "已保存，自动转发已开启。" : "已保存，自动转发已关闭。"))
        } catch { show(error.localizedDescription, error: true) }
    }

    private func retry() async {
        guard !busy else { return }
        busy = true
        defer { busy = false }
        do {
            status = try await APIClient().send("api/sms/email/retry")
            show("已安排重试。")
        } catch { show(error.localizedDescription, error: true) }
    }

    private func show(_ message: String, error: Bool = false) {
        feedback = message
        failed = error
    }
}
