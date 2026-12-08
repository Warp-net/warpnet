import SwiftUI

@MainActor
enum MediaTraceNotice {
  static var isAcknowledged = false
}

extension StatusEditor {
  @MainActor
  struct MediaNoticeView: View {
    let viewModel: ViewModel
    @State private var isUnderstood = false

    var body: some View {
      NavigationStack {
        ScrollView {
          VStack(alignment: .leading, spacing: 16) {
            Text("status.editor.media-notice.title")
              .font(.title3.bold())
            Text("status.editor.media-notice.body")
            Toggle("status.editor.media-notice.understood", isOn: $isUnderstood)
              .font(.headline)
          }
          .padding()
        }
        .toolbar {
          ToolbarItem(placement: .cancellationAction) {
            Button("action.cancel") {
              viewModel.answerMediaNotice(isAccepted: false)
            }
          }
          ToolbarItem(placement: .confirmationAction) {
            Button("status.editor.media-notice.continue") {
              viewModel.answerMediaNotice(isAccepted: true)
            }
            .disabled(!isUnderstood)
          }
        }
      }
    }
  }
}
