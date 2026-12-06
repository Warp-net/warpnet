// demo mode
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    signInUser: vi.fn(),
    isFirstRun: vi.fn(),
    consumePendingDeepLink: vi.fn(),
    isDesktopNode: vi.fn(),
    selectNetwork: vi.fn(),
    network: vi.fn(),
    resumeSession: vi.fn(),
    isDemo: vi.fn(),
  },
}));

import Root from '@/views/Root.vue';
import { warpnetService } from '@/service/service';

const routerPush = vi.fn();

const renderRoot = () => render(Root, {
  global: {
    mocks: { $router: { push: routerPush, replace: vi.fn() } },
    directives: { escape: () => {} },
    stubs: {
      LogInComponent: { template: '<div data-testid="login-stub">login</div>' },
      ProgressBar: true,
    },
  },
});

beforeEach(() => {
  vi.clearAllMocks();
  vi.spyOn(console, 'log').mockImplementation(() => {});
  warpnetService.resumeSession.mockResolvedValue(false);
  warpnetService.isFirstRun.mockResolvedValue(false);
  warpnetService.signInUser.mockResolvedValue(undefined);
});

describe('Root.vue demo mode', () => {
  it('lets a guest enter the demo without a password', async () => {
    warpnetService.isDemo.mockResolvedValue(true);
    renderRoot();

    await fireEvent.click(await screen.findByText('Enter the demo'));

    await waitFor(() => expect(routerPush).toHaveBeenCalledWith({ name: 'Home' }));
    expect(warpnetService.signInUser).toHaveBeenCalledWith({ username: 'guest', password: '' });
    expect(screen.getByTestId('login-stub')).toBeTruthy();
  });

  it('shows the error when the demo node refuses the guest', async () => {
    warpnetService.isDemo.mockResolvedValue(true);
    warpnetService.signInUser.mockRejectedValue(new Error('demo node is still starting'));
    renderRoot();

    await fireEvent.click(await screen.findByText('Enter the demo'));

    expect(await screen.findByRole('alert')).toHaveProperty('textContent', 'demo node is still starting');
    expect(routerPush).not.toHaveBeenCalled();
  });

  it('shows no demo button on a regular node', async () => {
    warpnetService.isDemo.mockResolvedValue(false);
    renderRoot();

    await screen.findByTestId('login-stub');
    expect(screen.queryByText('Enter the demo')).toBeNull();
  });
});
