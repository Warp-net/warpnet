// Modified by Warpnet. See NOTICE.

import DesignSystem
import Env
import Models
import Network
import SwiftUI

@MainActor
public struct ConversationsListView: View {
  @Environment(UserPreferences.self) private var preferences
  @Environment(RouterPath.self) private var routerPath
  @Environment(Client.self) private var client
  @Environment(Theme.self) private var theme

  @State private var viewModel = ConversationsListViewModel()
  @State private var isNewConversationPresented = false
  @State private var showsRequests = false

  @Binding var scrollToTopSignal: Int

  public init(scrollToTopSignal: Binding<Int>) {
    _scrollToTopSignal = scrollToTopSignal
  }

  private var conversations: Binding<[Conversation]> {
    if viewModel.isLoadingFirstPage {
      Binding.constant(Conversation.placeholders())
    } else {
      $viewModel.conversations
    }
  }

  public var body: some View {
    ScrollViewReader { proxy in
      ScrollView {
        scrollToTopView
        LazyVStack {
          Group {
            if showsRequests || requestCount > 0, !viewModel.isLoadingFirstPage {
              requestsRow
              Divider()
            }
            if conversations.wrappedValue.contains(where: isShown) || viewModel.isLoadingFirstPage {
              ForEach(conversations) { $conversation in
                if viewModel.isLoadingFirstPage {
                  ConversationsListRow(conversation: $conversation, viewModel: viewModel)
                    .padding(.horizontal, .layoutPadding)
                    .redacted(reason: .placeholder)
                    .allowsHitTesting(false)
                  Divider()
                } else if isShown(conversation) {
                  ConversationsListRow(conversation: $conversation, viewModel: viewModel)
                    .padding(.horizontal, .layoutPadding)
                  Divider()
                }
              }
            } else if conversations.isEmpty, !viewModel.isLoadingFirstPage, !viewModel.isError {
              EmptyView(iconName: "envelope",
                        title: "conversations.empty.title",
                        message: "conversations.empty.message")
            } else if viewModel.isError {
              ErrorView(title: "conversations.error.title",
                        message: "conversations.error.message",
                        buttonTitle: "conversations.error.button")
              {
                Task {
                  await viewModel.fetchConversations()
                }
              }
            }

            if viewModel.nextPage != nil {
              HStack {
                Spacer()
                ProgressView()
                Spacer()
              }
              .onAppear {
                if !viewModel.isLoadingNextPage {
                  Task {
                    await viewModel.fetchNextPage()
                  }
                }
              }
            }
          }
        }
        .padding(.top, .layoutPadding)
      }
      .scrollContentBackground(.hidden)
      .background(theme.primaryBackgroundColor)
      .navigationTitle("conversations.navigation-title")
      .navigationBarTitleDisplayMode(.inline)
      .toolbar {
        ToolbarItem(placement: .navigationBarTrailing) {
          Button {
            isNewConversationPresented = true
          } label: {
            Image(systemName: "plus.message")
          }
          .accessibilityLabel("warpnet.conversations.new.title")
        }
      }
      .sheet(isPresented: $isNewConversationPresented) {
        NewConversationView { conversation in
          routerPath.navigate(to: .conversationDetail(conversation: conversation))
        }
      }
      .onChange(of: scrollToTopSignal) {
        withAnimation {
          proxy.scrollTo(ScrollToView.Constants.scrollToTop, anchor: .top)
        }
      }
      .refreshable {
        // note: this Task wrapper should not be necessary, but it reportedly crashes without it
        // when refreshing on an empty list
        Task {
          HapticManager.shared.fireHaptic(.dataRefresh(intensity: 0.3))
          await viewModel.fetchConversations()
          HapticManager.shared.fireHaptic(.dataRefresh(intensity: 0.7))
        }
      }
      .onAppear {
        viewModel.client = client
        if client.isAuth {
          Task {
            await viewModel.fetchConversations()
          }
        }
      }
    }
  }

  private var requestCount: Int {
    viewModel.conversations.filter { $0.isRequest == true }.count
  }

  private func isShown(_ conversation: Conversation) -> Bool {
    (conversation.isRequest == true) == showsRequests
  }

  private var requestsRow: some View {
    Button {
      withAnimation {
        showsRequests.toggle()
      }
    } label: {
      HStack(alignment: .top, spacing: 8) {
        Image(systemName: showsRequests ? "chevron.backward" : "tray")
          .frame(width: 24)
        VStack(alignment: .leading, spacing: 2) {
          Text(showsRequests ? "warpnet.conversations.requests.back" : "warpnet.conversations.requests")
            .font(.scaledSubheadline)
            .fontWeight(.semibold)
          Text("warpnet.conversations.requests.hint")
            .font(.scaledFootnote)
            .foregroundStyle(.secondary)
        }
        Spacer()
        if !showsRequests {
          Text("\(requestCount)")
            .font(.scaledFootnote)
            .foregroundStyle(.secondary)
        }
      }
      .foregroundColor(theme.labelColor)
      .padding(.vertical, 4)
      .contentShape(Rectangle())
    }
    .buttonStyle(.plain)
    .padding(.horizontal, .layoutPadding)
  }

  private var scrollToTopView: some View {
    ScrollToView()
      .frame(height: .scrollToViewHeight)
      .onAppear {
        viewModel.scrollToTopVisible = true
      }
      .onDisappear {
        viewModel.scrollToTopVisible = false
      }
  }
}
