/* SPDX-License-Identifier: AGPL-3.0-or-later */
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';

vi.mock('@/service/service', () => ({
  warpnetService: {
    getOwnerProfile: vi.fn(),
    getMeshtasticSettings: vi.fn(),
    updateMeshtasticSettings: vi.fn(),
  },
}));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn() } }));

import SettingsMeshtastic from '@/views/Settings/Meshtastic.vue';
import { warpnetService } from '@/service/service';

const renderLoaded = async (saved) => {
  warpnetService.getMeshtasticSettings.mockResolvedValue(saved);
  render(SettingsMeshtastic, {
    global: {
      mocks: { $router: { push: vi.fn() } },
      stubs: { SideNav: true, DefaultRightBar: true, Loader: true },
    },
  });
  return screen.findByTestId('meshtastic-device');
};

describe('Settings/Meshtastic.vue', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.spyOn(console, 'error').mockImplementation(() => {});
    warpnetService.updateMeshtasticSettings.mockResolvedValue({});
  });

  it('shows the saved board and saves the edited channel', async () => {
    const device = await renderLoaded({ device: '/dev/ttyACM0', channel: 1 });
    expect(device.value).toBe('/dev/ttyACM0');

    await fireEvent.update(screen.getByTestId('meshtastic-channel'), '2');
    await fireEvent.click(screen.getByText('Save'));

    await waitFor(() => expect(warpnetService.updateMeshtasticSettings).toHaveBeenCalledWith({
      device: '/dev/ttyACM0', channel: 2,
    }));
    await waitFor(() => expect(screen.getByText('Settings saved')).toBeInTheDocument());
  });

  it('resets to the defaults with an empty update', async () => {
    await renderLoaded({ device: 'tcp://meshtastic.local', channel: 3 });

    await fireEvent.click(screen.getByText('Reset to defaults'));

    await waitFor(() => expect(warpnetService.updateMeshtasticSettings).toHaveBeenCalledWith({}));
  });

  it('tells when the node refuses', async () => {
    warpnetService.updateMeshtasticSettings.mockRejectedValue(new Error('channel must be between 1 and 7'));
    await renderLoaded({ device: '', channel: 1 });

    await fireEvent.click(screen.getByText('Save'));

    await waitFor(() => expect(screen.getByText('Failed to save')).toBeInTheDocument());
  });
});
