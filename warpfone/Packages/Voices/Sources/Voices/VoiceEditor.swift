import DesignSystem
import Env
import Models
import Network
import SwiftUI

@MainActor
@Observable private class VoiceDraft {
  var speaker = "" {
    didSet { if !isFilling { isSpeakerTouched = true } }
  }

  var title = "" {
    didSet { if !isFilling { isTitleTouched = true } }
  }

  var album = ""
  var notice: String?
  private(set) var stored: Voice?
  private(set) var isUploading = false
  private(set) var isSaving = false

  @ObservationIgnored private var isFilling = false
  @ObservationIgnored private var isSpeakerTouched = false
  @ObservationIgnored private var isTitleTouched = false
  @ObservationIgnored private var isClosed = false
  @ObservationIgnored private var isNew = false

  init(_ voice: Voice?) {
    stored = voice
    guard let voice else { return }
    fill(voice.speaker, voice.title)
    album = voice.album
  }

  var isReady: Bool {
    stored != nil && !isUploading && !isSaving && !title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
  }

  func upload(_ file: URL, to node: VoicesRepository, onSaved: @escaping @MainActor (Voice) -> Void) {
    isNew = true
    isUploading = true
    let fileName = file.lastPathComponent
    let names = Voice.names(fromFile: fileName)
    fill(names.speaker, names.title)
    Task {
      do {
        let sound = try await Self.read(file)
        let (voice, isDuplicate) = try await node.upload(sound, named: fileName)
        if isDuplicate {
          if !isClosed {
            notice = String(localized: "warpnet.voices.already-added")
            onSaved(voice)
          }
        } else {
          stored = voice
          if isClosed {
            try? await node.delete(voice)
          } else {
            fill(voice.speaker, voice.title)
          }
        }
      } catch {
        if !isClosed {
          notice = error.voiceText(or: "warpnet.voices.error.upload")
        }
      }
      isUploading = false
    }
  }

  func save(to node: VoicesRepository, onSaved: @escaping @MainActor (Voice) -> Void, close: @escaping @MainActor () -> Void) {
    guard isReady, let stored else { return }
    isSaving = true
    Task {
      do {
        try await onSaved(node.edit(stored, speaker: speaker, title: title, album: album))
        isClosed = true
        close()
      } catch {
        notice = error.voiceText(or: "warpnet.voices.error.save")
      }
      isSaving = false
    }
  }

  func cancel(on node: VoicesRepository?) {
    guard !isClosed else { return }
    isClosed = true
    guard isNew, let stored else { return }
    Task { try? await node?.delete(stored) }
  }

  private func fill(_ speaker: String, _ title: String) {
    isFilling = true
    if !isSpeakerTouched { self.speaker = speaker }
    if !isTitleTouched { self.title = title }
    isFilling = false
  }

  private nonisolated static func read(_ file: URL) async throws -> Data {
    let isScoped = file.startAccessingSecurityScopedResource()
    defer {
      if isScoped { file.stopAccessingSecurityScopedResource() }
    }
    let size = try file.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0
    guard size <= VoicesRepository.maxBytes else { throw VoiceError.tooLarge }
    return try Data(contentsOf: file)
  }
}

@MainActor
struct VoiceEditor: View {
  @Environment(\.dismiss) private var dismiss
  @Environment(Client.self) private var client
  @Environment(Theme.self) private var theme

  @State private var draft: VoiceDraft

  private let file: URL?
  private let onSaved: @MainActor (Voice) -> Void

  init(voice: Voice, onSaved: @escaping @MainActor (Voice) -> Void) {
    _draft = .init(initialValue: VoiceDraft(voice))
    file = nil
    self.onSaved = onSaved
  }

  init(file: URL, onSaved: @escaping @MainActor (Voice) -> Void) {
    _draft = .init(initialValue: VoiceDraft(nil))
    self.file = file
    self.onSaved = onSaved
  }

  var body: some View {
    NavigationStack {
      Form {
        Section {
          TextField("warpnet.voices.speaker", text: $draft.speaker)
          TextField("warpnet.voices.title", text: $draft.title)
          TextField("warpnet.voices.album.optional", text: $draft.album)
        } footer: {
          if draft.isUploading {
            Label { Text("warpnet.voices.uploading") } icon: { ProgressView() }
          } else if draft.speaker.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            Text("warpnet.voices.speaker.hint")
          }
        }
        .listRowBackground(theme.primaryBackgroundColor)
      }
      .scrollContentBackground(.hidden)
      .background(theme.secondaryBackgroundColor)
      .navigationTitle(file == nil ? "warpnet.voices.edit" : "warpnet.voices.new")
      .navigationBarTitleDisplayMode(.inline)
      .toolbar {
        ToolbarItem(placement: .cancellationAction) {
          Button("action.cancel") { dismiss() }
        }
        ToolbarItem(placement: .confirmationAction) {
          Button("action.save") {
            if let node = client.voices { draft.save(to: node, onSaved: onSaved) { dismiss() } }
          }
          .disabled(!draft.isReady)
        }
      }
    }
    .presentationDetents([.medium, .large])
    .interactiveDismissDisabled(draft.isSaving)
    .onAppear {
      guard let file, let node = client.voices, !draft.isUploading, draft.stored == nil else { return }
      draft.upload(file, to: node, onSaved: onSaved)
    }
    .alert(Text(draft.notice ?? ""),
           isPresented: Binding(get: { draft.notice != nil }, set: { if !$0 { draft.notice = nil } }))
    {
      Button("alert.button.ok") {
        if draft.stored == nil { dismiss() }
      }
    }
    .onDisappear {
      draft.cancel(on: client.voices)
    }
  }
}

private struct PickedFile: Identifiable {
  let url: URL

  var id: URL { url }
}

@MainActor
private struct VoiceUpload: ViewModifier {
  @Binding var isPresented: Bool
  let onSaved: @MainActor (Voice) -> Void

  @State private var picked: PickedFile?

  func body(content: Content) -> some View {
    content
      .fileImporter(isPresented: $isPresented, allowedContentTypes: [.mp3]) { result in
        picked = (try? result.get()).map(PickedFile.init)
      }
      .sheet(item: $picked) { file in
        VoiceEditor(file: file.url, onSaved: onSaved)
      }
  }
}

extension View {
  @MainActor
  func voiceUpload(isPresented: Binding<Bool>, onSaved: @escaping @MainActor (Voice) -> Void) -> some View {
    modifier(VoiceUpload(isPresented: isPresented, onSaved: onSaved))
  }
}
