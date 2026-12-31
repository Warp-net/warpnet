import Models
import SwiftUI
import UIKit

public extension StatusEditor.ViewModel {
  enum Mode {
    case replyTo(status: Status)
    case new
    case edit(status: Status)
    case redraft(status: Status)
    case quote(status: Status)
    case mention(account: Account)
    var isEditing: Bool {
      switch self {
      case .edit:
        true
      default:
        false
      }
    }

    var replyToStatus: Status? {
      switch self {
      case let .replyTo(status):
        status
      default:
        nil
      }
    }

    var inReplyToId: String? {
      switch self {
      case let .replyTo(status):
        status.id
      case let .redraft(status):
        status.inReplyToId
      default:
        nil
      }
    }

    var acceptsVoices: Bool {
      switch self {
      case .new, .mention, .redraft:
        true
      case let .replyTo(status):
        (status.reblog?.isSponsored ?? status.isSponsored) != true
      case .edit, .quote:
        false
      }
    }

    var title: LocalizedStringKey {
      switch self {
      case .new, .mention, .redraft:
        "status.editor.mode.new"
      case .edit:
        "status.editor.mode.edit"
      case let .replyTo(status):
        "status.editor.mode.reply-\(status.reblog?.account.displayNameWithoutEmojis ?? status.account.displayNameWithoutEmojis)"
      case let .quote(status):
        "status.editor.mode.quote-\(status.reblog?.account.displayNameWithoutEmojis ?? status.account.displayNameWithoutEmojis)"
      }
    }
  }
}
