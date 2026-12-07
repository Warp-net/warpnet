// Modified by Warpnet. See NOTICE.

import DesignSystem
import Env
import Models
import Network
import SwiftUI

@MainActor
public struct NotificationsListView: View {
  @Environment(\.scenePhase) private var scenePhase
  @Environment(\.isSecondaryColumn) private var isSecondaryColumn
  @Environment(Theme.self) private var theme
  @Environment(StreamWatcher.self) private var watcher
  @Environment(Client.self) private var client
  @Environment(RouterPath.self) private var routerPath
  @Environment(CurrentAccount.self) private var account
  @State private var viewModel = NotificationsViewModel()
  @Binding var scrollToTopSignal: Int

  let lockedType: Models.Notification.NotificationType?

  public init(lockedType: Models.Notification.NotificationType?, scrollToTopSignal: Binding<Int>) {
    self.lockedType = lockedType
    _scrollToTopSignal = scrollToTopSignal
  }

  public var body: some View {
    ScrollViewReader { proxy in
      List {
        scrollToTopView
        topPaddingView
        notificationsView
      }
      .id(account.account?.id)
      .environment(\.defaultMinListRowHeight, 1)
      .listStyle(.plain)
      .onChange(of: scrollToTopSignal) {
        withAnimation {
          proxy.scrollTo(ScrollToView.Constants.scrollToTop, anchor: .top)
        }
      }
    }
    .toolbar {
      ToolbarItem(placement: .principal) {
        let title: LocalizedStringKey = lockedType?.menuTitle()
          ?? (viewModel.isUnfamiliarSelected ? "warpnet.notifications.unfamiliar" : viewModel.selectedType?.menuTitle())
          ?? "notifications.navigation-title"
        if lockedType == nil {
          Text(title)
            .font(.headline)
            .accessibilityRepresentation {
              Menu(title) {}
            }
            .accessibilityAddTraits(.isHeader)
            .accessibilityRemoveTraits(.isButton)
            .accessibilityRespondsToUserInteraction(true)
        } else {
          Text(title)
            .font(.headline)
            .accessibilityAddTraits(.isHeader)
        }
      }
    }
    .toolbar {
      if lockedType == nil {
        ToolbarTitleMenu {
          Button {
            viewModel.isUnfamiliarSelected = false
            viewModel.selectedType = nil
            Task {
              await viewModel.fetchNotifications()
            }
          } label: {
            Label("notifications.navigation-title", systemImage: "bell.fill")
          }
          Divider()
          ForEach(Notification.NotificationType.allCases, id: \.self) { type in
            Button {
              viewModel.isUnfamiliarSelected = false
              viewModel.selectedType = type
              Task {
                await viewModel.fetchNotifications()
              }
            } label: {
              Label {
                Text(type.menuTitle())
              } icon: {
                type.icon
              }
            }
          }
          Divider()
          Button {
            viewModel.selectedType = nil
            viewModel.isUnfamiliarSelected = true
            Task {
              await viewModel.fetchNotifications()
            }
          } label: {
            Label("warpnet.notifications.unfamiliar", systemImage: "person.crop.circle.badge.questionmark")
          }
        }
      }
    }
    .onChange(of: watcher.openedPushId, initial: true) { _, id in
      guard let id, lockedType == nil, !isSecondaryColumn else { return }
      watcher.openedPushId = nil
      Task {
        await openPush(id)
      }
    }
    .navigationBarTitleDisplayMode(.inline)
    .scrollContentBackground(.hidden)
    .background(theme.primaryBackgroundColor)
    .onAppear {
      viewModel.client = client
      viewModel.currentAccount = account
      if let lockedType {
        viewModel.isLockedType = true
        viewModel.selectedType = lockedType
      } else {
        viewModel.loadSelectedType()
      }
      Task {
        await viewModel.fetchNotifications()
      }
    }
    .refreshable {
      HapticManager.shared.fireHaptic(.dataRefresh(intensity: 0.3))
      await viewModel.fetchNotifications()
      HapticManager.shared.fireHaptic(.dataRefresh(intensity: 0.7))
    }
    .onChange(of: watcher.events.count) { oldCount, newCount in
      guard newCount > oldCount else { return }
      viewModel.handleEvents(Array(watcher.events[oldCount...]))
    }
    .onChange(of: scenePhase) { _, newValue in
      switch newValue {
      case .active:
        Task {
          await viewModel.fetchNotifications()
        }
      default:
        break
      }
    }
  }

  @ViewBuilder
  private var notificationsView: some View {
    switch viewModel.state {
    case .loading:
      ForEach(ConsolidatedNotification.placeholders()) { notification in
        NotificationRowView(notification: notification,
                            client: client,
                            routerPath: routerPath)
          .listRowInsets(.init(top: 12,
                               leading: .layoutPadding + 4,
                               bottom: 0,
                               trailing: .layoutPadding))
           .listRowBackground(theme.primaryBackgroundColor)
          .redacted(reason: .placeholder)
          .allowsHitTesting(false)
      }

    case let .display(notifications, nextPageState):
      if notifications.isEmpty {
        EmptyView(iconName: "bell.slash",
                  title: "notifications.empty.title",
                  message: "notifications.empty.message")
          .listRowBackground(theme.primaryBackgroundColor)
          .listSectionSeparator(.hidden)
      } else {
        ForEach(notifications) { notification in
          NotificationRowView(notification: notification,
                              client: client,
                              routerPath: routerPath)
            .listRowInsets(.init(top: 12,
                                 leading: .layoutPadding + 4,
                                 bottom: 6,
                                 trailing: .layoutPadding))
            .listRowBackground(notification.type == .mention && lockedType != .mention ?
              theme.secondaryBackgroundColor : theme.primaryBackgroundColor)
            .id(notification.id)
        }
      }

      switch nextPageState {
      case .none:
        EmptyView()
      case .hasNextPage:
        loadingRow
          .onAppear {
            Task {
              await viewModel.fetchNextPage()
            }
          }
      case .loadingNextPage:
        loadingRow
      }

    case .error:
      ErrorView(title: "notifications.error.title",
                message: "notifications.error.message",
                buttonTitle: "action.retry")
      {
        Task {
          await viewModel.fetchNotifications()
        }
      }
      .listRowBackground(theme.primaryBackgroundColor)
      .listSectionSeparator(.hidden)
    }
  }

  private var loadingRow: some View {
    HStack {
      Spacer()
      ProgressView()
      Spacer()
    }
    .listRowInsets(.init(top: .layoutPadding,
                         leading: .layoutPadding + 4,
                         bottom: .layoutPadding,
                         trailing: .layoutPadding))
    .listRowBackground(theme.primaryBackgroundColor)
  }

  private var topPaddingView: some View {
    HStack {}
      .listRowBackground(Color.clear)
      .listRowSeparator(.hidden)
      .listRowInsets(.init())
      .frame(height: .layoutPadding)
      .accessibilityHidden(true)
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

  private func openPush(_ id: String) async {
    guard let notification: Models.Notification = try? await client.get(endpoint: Notifications.notification(id: id))
    else { return }
    _ = try? await client.post(endpoint: Notifications.markRead(id: id))
    switch notification.supportedType {
    case .message:
      if let conversation: Conversation = try? await client.post(endpoint: Chats.open(accountId: notification.account.id,
                                                                                          accept: false)) {
        routerPath.navigate(to: .conversationDetail(conversation: conversation))
      }
    case .mention, .favourite, .reblog:
      if let status = notification.status {
        routerPath.navigate(to: .statusDetailWithStatus(status: status))
      }
    case .follow, .newUser:
      routerPath.navigate(to: .accountDetailWithAccount(account: notification.account))
    default:
      break
    }
  }
}
