// Modified by Warpnet. See NOTICE.

import Foundation
import Models
import Network
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

@MainActor
@Observable class ConversationDetailViewModel {
  var client: Client?

  var conversation: Conversation

  var isLoadingMessages: Bool = true
  var messages: [Status] = []

  var isSendingMessage: Bool = false
  var newMessageText: String = ""
  var pickedMedia: [PhotosPickerItem] = []
  var sendError: String?

  private struct MediaLimitError: LocalizedError {
    var errorDescription: String? {
      String(localized: "warpnet.conversations.media.limit")
    }
  }

  init(conversation: Conversation) {
    self.conversation = conversation
  }

  @discardableResult
  func fetchMessages() async -> Bool {
    guard let client else { return false }
    do {
      let fetched: [Status] = try await client.get(endpoint: Chats.messages(chatId: conversation.id))
      isLoadingMessages = false
      let hasNew = fetched.last?.id != messages.last?.id
      messages = fetched
      return hasNew
    } catch {
      isLoadingMessages = false
      return false
    }
  }

  func postMessage() async {
    guard let client, let receiver = conversation.accounts.first else { return }
    isSendingMessage = true
    do {
      let mediaIds = try await uploadPickedMedia(client)
      let status: Status = try await client.post(endpoint: Chats.send(chatId: conversation.id,
                                                                     receiverId: receiver.id,
                                                                     text: newMessageText,
                                                                     mediaIds: mediaIds))
      appendNewStatus(status: status)
      withAnimation {
        newMessageText = ""
        pickedMedia = []
        isSendingMessage = false
      }
    } catch {
      sendError = error.localizedDescription
      isSendingMessage = false
    }
  }

  /// Up to four images, or one video on its own.
  private func uploadPickedMedia(_ client: Client) async throws -> [String] {
    let hasVideo = pickedMedia.contains { item in item.supportedContentTypes.contains { $0.conforms(to: .movie) } }
    guard pickedMedia.count <= 4, !hasVideo || pickedMedia.count == 1 else {
      throw MediaLimitError()
    }
    var ids: [String] = []
    for item in pickedMedia {
      guard let data = try await item.loadTransferable(type: Data.self) else { continue }
      let attachment: MediaAttachment
      if let movie = item.supportedContentTypes.first(where: { $0.conforms(to: .movie) }) {
        attachment = try await client.mediaUpload(endpoint: Media.chatMedias,
                                                  mimeType: movie.preferredMIMEType ?? "video/mp4",
                                                  filename: "video",
                                                  data: data)
      } else {
        guard let jpeg = Self.jpeg(data) else { continue }
        attachment = try await client.mediaUpload(endpoint: Media.chatMedias,
                                                  mimeType: "image/jpeg",
                                                  filename: "image.jpg",
                                                  data: jpeg)
      }
      ids.append(attachment.id)
    }
    return ids
  }

  private static func jpeg(_ data: Data) -> Data? {
    guard let image = UIImage(data: data) else { return nil }
    let scale = min(1, 2048 / max(image.size.width, image.size.height, 1))
    let size = CGSize(width: image.size.width * scale, height: image.size.height * scale)
    let resized = scale < 1 ? image.preparingThumbnail(of: size) ?? image : image
    return resized.jpegData(compressionQuality: 0.8)
  }

  func handleEvent(event: any StreamEvent) {
    if let event = event as? StreamEventDelete {
      messages.removeAll { $0.id == event.status }
    }
  }

  private func appendNewStatus(status: Status) {
    if !messages.contains(where: { $0.id == status.id }) {
      messages.append(status)
    }
  }
}
