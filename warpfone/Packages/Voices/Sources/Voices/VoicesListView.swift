import DesignSystem
import Env
import Models
import Network
import SwiftUI

@MainActor
public struct VoicesListView: View {
  @Environment(Client.self) private var client
  @Environment(RouterPath.self) private var routerPath
  @Environment(Theme.self) private var theme

  private let model: VoicesModel

  public init(model: VoicesModel) {
    self.model = model
  }

  public var body: some View {
    Group {
      header
      if model.isUpdates {
        ForEach(model.page.voices.grouped { $0.isSameUpdate(as: $1) }, id: \.first?.key) { voices in
          updates(voices)
        }
      } else {
        ForEach(model.page.voices.grouped { $0.isSameSpeaker(as: $1) }, id: \.first?.key) { voices in
          speakerHeader(voices)
          ForEach(voices, id: \.key) { voice in
            makeRow(voice)
          }
        }
      }
      footer
    }
    .listRowSeparator(.hidden)
    .listRowBackground(theme.primaryBackgroundColor)
    .onAppear {
      model.open(client)
    }
  }

  private var header: some View {
    VStack(alignment: .leading, spacing: 8) {
      if model.isSelf {
        HStack(spacing: 8) {
          makeChip("warpnet.voices.mine", isUpdates: false)
          makeChip("warpnet.voices.updates", isUpdates: true)
        }
      }
      if !model.isUpdates {
        HStack {
          if model.page.total > 0 {
            Text("warpnet.voices.count \(model.page.total)")
          }
          Spacer()
          if model.isSelf {
            Button("warpnet.voices.upload") { model.isUploading = true }
              .buttonStyle(.bordered)
          }
        }
      }
      if !model.page.voices.isEmpty {
        if model.isFailed {
          Text("warpnet.voices.saved-shown")
        } else if model.page.isOffline {
          Text("warpnet.voices.owner-offline")
        }
      }
    }
    .font(.scaledFootnote)
    .foregroundStyle(.secondary)
  }

  private func makeChip(_ title: LocalizedStringKey, isUpdates: Bool) -> some View {
    let isSelected = model.isUpdates == isUpdates
    return Button(title) { model.show(updates: isUpdates) }
      .buttonStyle(.bordered)
      .tint(isSelected ? theme.tintColor : .secondary)
      .accessibilityAddTraits(isSelected ? .isSelected : [])
  }

  private func speakerHeader(_ voices: [Voice]) -> some View {
    let speaker = voices[0].speaker.isEmpty ? String(localized: "warpnet.voices.no-speaker") : voices[0].speaker
    return HStack {
      Text(speaker)
        .font(.scaledHeadline)
        .foregroundStyle(theme.tintColor)
      Spacer()
      VoiceButton(icon: "play.circle", label: "warpnet.voices.play-all-\(speaker)") {
        VoicePlayer.shared.play(voices[0], from: model.list(of: voices) { $0.isSameSpeaker(as: $1) })
      }
    }
  }

  @ViewBuilder
  private func updates(_ voices: [Voice]) -> some View {
    let first = voices[0]
    let age = first.createdDate?.formatted(.relative(presentation: .named)) ?? ""
    Button {
      routerPath.navigate(to: .accountDetail(id: first.userId))
    } label: {
      VStack(alignment: .leading, spacing: 0) {
        UserName(userId: first.userId) { "\($0)" }
          .font(.scaledHeadline)
          .foregroundStyle(theme.tintColor)
        Text("warpnet.voices.update-count \(voices.count) \(age)")
          .font(.scaledFootnote)
          .foregroundStyle(.secondary)
      }
    }
    .buttonStyle(.borderless)
    ForEach(voices, id: \.key) { voice in
      VoiceRow(voice: voice, list: model.list) {
        AddVoiceButton(voice: voice)
      }
    }
  }

  private func makeRow(_ voice: Voice) -> some View {
    VoiceRow(voice: voice, list: model.list, note: voice.album) {
      AddVoiceButton(voice: voice)
      if model.isSelf {
        if voice.isCopying {
          CopyMark(state: .init(of: voice), ownerId: voice.sourceUserId ?? "")
        }
        makeMenu(voice)
      } else if !voice.album.isEmpty {
        Menu {
          playAlbumButton(voice)
        } label: {
          menuIcon
        }
      }
    }
  }

  private func playAlbumButton(_ voice: Voice) -> some View {
    Button("warpnet.voices.play-album-\(voice.album)") {
      guard let album = model.page.voices.grouped(by: { $0.isSameAlbum(as: $1) }).first(where: { $0.contains(voice) }) else { return }
      VoicePlayer.shared.play(album[0], from: model.list(of: album) { $0.isSameAlbum(as: $1) })
    }
  }

  private func makeMenu(_ voice: Voice) -> some View {
    let voices = model.page.voices
    return Menu {
      if !voice.album.isEmpty {
        playAlbumButton(voice)
        Button("warpnet.voices.album.edit") { model.editedAlbum = voice }
      }
      Button("warpnet.voices.edit") { model.edited = voice }
      Button("warpnet.voices.move-up") { model.move(voice, by: -1) }
        .disabled(voices.shifting(voice, by: -1) == nil)
      Button("warpnet.voices.move-down") { model.move(voice, by: 1) }
        .disabled(voices.shifting(voice, by: 1) == nil && !(model.page.hasMore && voices.last?.key == voice.key))
      Button("warpnet.voices.delete", role: .destructive) { model.removed = voice }
    } label: {
      menuIcon
    }
  }

  private var menuIcon: some View {
    Image(systemName: "ellipsis")
      .frame(width: 36, height: 36)
      .contentShape(Rectangle())
      .foregroundStyle(.secondary)
      .accessibilityLabel("warpnet.voices.menu")
  }

  @ViewBuilder
  private var footer: some View {
    if model.isLoading {
      ProgressView()
        .frame(maxWidth: .infinity)
        .padding()
    } else if model.page.hasMore, !model.isFailed {
      Color.clear
        .frame(height: 1)
        .onAppear { model.loadMore() }
    } else if model.page.voices.isEmpty {
      if model.isFailed {
        VStack(spacing: 8) {
          VoiceNotice(text: "warpnet.voices.error.load")
          Button("action.retry") {
            Task { await model.refresh() }
          }
          .buttonStyle(.bordered)
        }
        .frame(maxWidth: .infinity)
      } else {
        VoiceNotice(text: emptyReason)
      }
    }
  }

  private var emptyReason: LocalizedStringKey {
    if model.isUpdates { return "warpnet.voices.empty.updates" }
    if model.page.isUnsupported { return "warpnet.voices.empty.old" }
    if model.page.isOffline { return "warpnet.voices.empty.offline" }
    return model.isSelf ? "warpnet.voices.empty.own" : "warpnet.voices.empty.foreign"
  }
}

@MainActor
struct VoiceNotice: View {
  let text: LocalizedStringKey

  var body: some View {
    Text(text)
      .font(.scaledSubheadline)
      .foregroundStyle(.secondary)
      .multilineTextAlignment(.center)
      .frame(maxWidth: .infinity)
      .padding()
  }
}

@MainActor
private struct VoicesDialogs: ViewModifier {
  @Bindable var model: VoicesModel

  @State private var albumTitle = ""

  func body(content: Content) -> some View {
    content
      .voiceUpload(isPresented: $model.isUploading) { model.saved($0) }
      .sheet(item: $model.edited) { voice in
        VoiceEditor(voice: voice) { model.saved($0) }
      }
      .alert("warpnet.voices.album.edit", isPresented: isShown(\.editedAlbum), presenting: model.editedAlbum) { voice in
        TextField("warpnet.voices.album.name", text: $albumTitle)
        Button("action.save") {
          if !albumTitle.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { model.renameAlbum(of: voice, to: albumTitle) }
        }
        Button("warpnet.voices.album.delete", role: .destructive) { model.deleteAlbum(of: voice) }
        Button("action.cancel", role: .cancel) {}
      } message: { _ in
        Text("warpnet.voices.album.delete-note")
      }
      .onChange(of: model.editedAlbum) { _, voice in
        if let voice { albumTitle = voice.album }
      }
      .alert("warpnet.voices.delete-question-\(model.removed?.name ?? "")",
             isPresented: isShown(\.removed),
             presenting: model.removed)
      { voice in
        Button("warpnet.voices.delete", role: .destructive) { model.delete(voice) }
        Button("action.cancel", role: .cancel) {}
      }
      .task(id: model.isCopying) {
        if model.isCopying { await model.watchCopying() }
      }
  }

  private func isShown(_ voice: ReferenceWritableKeyPath<VoicesModel, Voice?>) -> Binding<Bool> {
    Binding(get: { model[keyPath: voice] != nil }, set: { if !$0 { model[keyPath: voice] = nil } })
  }
}

public extension View {
  @MainActor
  func voicesDialogs(_ model: VoicesModel) -> some View {
    modifier(VoicesDialogs(model: model))
  }
}
