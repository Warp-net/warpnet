// Modified by Warpnet. See NOTICE.

import DesignSystem
import Env
import Models
import SwiftUI
import Voices

struct StatusRowContentView: View {
  @Environment(\.redactionReasons) private var reasons
  @Environment(\.isCompact) private var isCompact
  @Environment(\.isStatusFocused) private var isFocused

  @Environment(Theme.self) private var theme
  @Environment(UserPreferences.self) private var userPreferences

  var viewModel: StatusRowViewModel

  // Media of an author outside the trust circle is not fetched until asked for.
  private var isMediaWithheld: Bool {
    viewModel.finalStatus.isFromUnfamiliar == true && !userPreferences.showUnfamiliarMedia
      && !viewModel.isUnfamiliarMediaRevealed
  }

  var body: some View {
    StatusRowTextView(viewModel: viewModel)
    if let poll = viewModel.finalStatus.poll {
      StatusPollView(poll: poll, status: viewModel.finalStatus)
    }

    if !reasons.contains(.placeholder),
       !isCompact,
       viewModel.isEmbedLoading || viewModel.embeddedStatus != nil
    {
      if let embeddedStatus = viewModel.embeddedStatus {
        StatusEmbeddedView(status: embeddedStatus,
                           client: viewModel.client,
                           routerPath: viewModel.routerPath)
          .fixedSize(horizontal: false, vertical: true)
          .transition(.opacity)
      } else {
        StatusEmbeddedView(status: Status.placeholder(),
                           client: viewModel.client,
                           routerPath: viewModel.routerPath)
          .fixedSize(horizontal: false, vertical: true)
          .redacted(reason: .placeholder)
          .transition(.opacity)
      }
    }

    if !viewModel.finalStatus.mediaAttachments.isEmpty, isMediaWithheld {
      HStack {
        Label("warpnet.status.unfamiliar-media", systemImage: "eye.slash")
          .font(.scaledFootnote)
          .foregroundStyle(.secondary)
        Spacer()
        Button("warpnet.status.unfamiliar-media.show") {
          viewModel.isUnfamiliarMediaRevealed = true
        }
        .buttonStyle(.bordered)
        .font(.scaledFootnote)
      }
      .padding(12)
      .overlay(RoundedRectangle(cornerRadius: 8).stroke(.gray.opacity(0.35), lineWidth: 1))
      .padding(.vertical, 4)
    } else if !viewModel.finalStatus.mediaAttachments.isEmpty {
      HStack {
        StatusRowMediaPreviewView(attachments: viewModel.finalStatus.mediaAttachments)
        if theme.statusDisplayStyle == .compact {
          Spacer()
        }
      }
      .accessibilityHidden(isFocused == false)
      .padding(.vertical, 4)
    }

    if let voices = viewModel.finalStatus.voices, !voices.isEmpty {
      AttachedVoicesView(voices: voices, listId: "tweet-\(viewModel.finalStatus.id)")
        .padding(.vertical, 4)
    }
  }
}
