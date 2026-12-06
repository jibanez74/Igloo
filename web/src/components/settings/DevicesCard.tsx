import { useId, useLayoutEffect, useRef, useState } from "react";
import type { SubmitEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Spinner } from "@/components/ui/spinner";
import { Pencil, Smartphone, Tv } from "lucide-react";
import ConfirmDialog from "@/components/shared/ConfirmDialog";
import SettingsCardHeader from "@/components/settings/SettingsCardHeader";
import { useFocusHandoff } from "@/hooks/useFocusHandoff";
import { renameDevice, revokeDevice } from "@/lib/api";
import { MOTION_SETTINGS_SURFACE_CLASS } from "@/lib/constants";
import { parseServerTimestamp } from "@/lib/format";
import { devicesQueryOpts } from "@/lib/query-opts";
import { showSuccess, showActionFailed } from "@/lib/toast-helpers";
import type { DeviceType } from "@/types/devices";
import { apiErrorMessage } from "@/lib/is-api-failure";

function formatDeviceDate(value: string) {
  const date = parseServerTimestamp(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }
  return date.toLocaleDateString();
}

function devicePlatformLabel(device: DeviceType) {
  const parts = [device.platform, device.app_version].filter(Boolean);
  return parts.join(" · ");
}

export default function DevicesCard() {
  const queryClient = useQueryClient();
  const { data, isLoading } = useQuery(devicesQueryOpts());
  const renameInputId = useId();
  const [deviceToRevoke, setDeviceToRevoke] = useState<DeviceType | null>(null);
  const [deviceToRename, setDeviceToRename] = useState<DeviceType | null>(null);
  const [renameValue, setRenameValue] = useState("");
  // The Revoke button that opened the dialog. Held from the click, not by a
  // ref on the row: that ref was detached as soon as the dialog's state was
  // cleared, before the dialog looked for where to return focus.
  const revokeButtonRef = useRef<HTMLButtonElement | null>(null);
  const titleRef = useRef<HTMLHeadingElement | null>(null);
  const listRef = useRef<HTMLUListElement | null>(null);
  const renameFormRef = useRef<HTMLFormElement | null>(null);
  const renameInputRef = useRef<HTMLInputElement | null>(null);
  // The rename form's Save disables itself while it saves; the name it is
  // saving takes focus, and keeps it if the save fails.
  useFocusHandoff(renameFormRef, renameInputRef);
  // The device whose Rename button takes focus once its form has closed.
  const refocusRenameRef = useRef<number | null>(null);

  useLayoutEffect(() => {
    const id = refocusRenameRef.current;
    if (id === null || deviceToRename) return;
    refocusRenameRef.current = null;
    listRef.current
      ?.querySelector<HTMLElement>(`[data-rename-device="${id}"]`)
      ?.focus();
  });

  const closeRename = () => {
    // Only while focus is still in the form: a reader who moved on while the
    // save ran keeps their place.
    if (
      deviceToRename &&
      renameFormRef.current?.contains(document.activeElement)
    ) {
      refocusRenameRef.current = deviceToRename.id;
    }
    setDeviceToRename(null);
  };

  const revokeMutation = useSessionMutation({
    mutationFn: (id: number) => revokeDevice(id),
    onSuccess: (res, id) => {
      if (res.error) {
        showActionFailed("revoke device", res);
        return;
      }
      showSuccess("Device revoked");
      // Out of the list now, not at the next refetch: the dialog is about
      // to close, and focus must not return to a row that is going away.
      queryClient.setQueryData(devicesQueryOpts().queryKey, current =>
        current?.error === false
          ? {
              ...current,
              data: {
                ...current.data,
                devices: current.data.devices.filter(
                  device => device.id !== id,
                ),
              },
            }
          : current,
      );
      void queryClient.invalidateQueries({ queryKey: devicesQueryOpts().queryKey });
    },
    onError: () => {
      showActionFailed("revoke device", "An unexpected error occurred");
    },
    onSettled: () => {
      setDeviceToRevoke(null);
    },
  });

  const renameMutation = useSessionMutation({
    mutationFn: ({ id, name }: { id: number; name: string }) =>
      renameDevice(id, name),
    onSuccess: res => {
      if (res.error) {
        showActionFailed("rename device", res);
        return;
      }
      showSuccess("Device renamed");
      closeRename();
      void queryClient.invalidateQueries({ queryKey: devicesQueryOpts().queryKey });
    },
    onError: () => {
      showActionFailed("rename device", "An unexpected error occurred");
    },
  });

  const handleRenameSubmit = (event: SubmitEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!deviceToRename) return;

    const name = renameValue.trim();
    if (!name || name === deviceToRename.name) {
      closeRename();
      return;
    }

    renameMutation.mutate({ id: deviceToRename.id, name });
  };

  const devices =
    data?.error === false && data.data?.devices ? data.data.devices : [];

  return (
    <Card className={MOTION_SETTINGS_SURFACE_CLASS}>
      <SettingsCardHeader
        icon={Smartphone}
        title="Devices"
        description="TV and mobile apps signed in to your account."
        titleRef={titleRef}
      />
      <CardContent className="max-w-2xl">
        {isLoading ? (
          <p
            role="status"
            className="flex items-center gap-3 text-sm text-muted-foreground"
          >
            <Spinner tone="primary" aria-hidden="true" />
            Loading devices...
          </p>
        ) : data?.error ? (
          <p className="text-sm text-destructive" role="alert">
            {apiErrorMessage(data, "Couldn’t load your devices.")}
          </p>
        ) : devices.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No devices connected. Use Quick Connect or sign in from a device to
            pair it.
          </p>
        ) : (
          <ul
            ref={listRef}
            className="divide-y divide-border/50"
            role="list"
            aria-label="Connected devices"
          >
            {devices.map(device => {
              const isTv = device.platform.toLowerCase().includes("tv");
              const PlatformIcon = isTv ? Tv : Smartphone;
              const isRenaming = deviceToRename?.id === device.id;

              return (
                <li
                  key={device.id}
                  className="flex flex-col gap-2 py-3 sm:flex-row sm:items-center sm:justify-between"
                >
                  <div className="flex min-w-0 items-center gap-3">
                    <PlatformIcon
                      className="size-5 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                    <div className="min-w-0">
                      {isRenaming ? (
                        <form
                          ref={renameFormRef}
                          onSubmit={handleRenameSubmit}
                          onKeyDown={event => {
                            if (event.key !== "Escape") return;
                            event.preventDefault();
                            closeRename();
                          }}
                          className="flex flex-col gap-2 sm:flex-row sm:items-center"
                        >
                          <Label htmlFor={renameInputId} className="sr-only">
                            New name for {device.name}
                          </Label>
                          <Input
                            ref={renameInputRef}
                            id={renameInputId}
                            value={renameValue}
                            onChange={e => setRenameValue(e.target.value)}
                            maxLength={100}
                            autoFocus
                            variant="outline"
                            size="sm"
                          />
                          <div className="flex gap-2">
                            <Button
                              type="submit"
                              size="sm"
                              variant="accent"
                              disabled={renameMutation.isPending}
                            >
                              {renameMutation.isPending ? (
                                <Spinner aria-hidden="true" />
                              ) : null}
                              {renameMutation.isPending ? "Saving..." : "Save"}
                            </Button>
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              onClick={closeRename}
                            >
                              Cancel
                            </Button>
                          </div>
                        </form>
                      ) : (
                        <p className="truncate text-sm font-medium text-foreground">
                          {device.name}
                        </p>
                      )}
                      <p className="truncate text-xs text-muted-foreground">
                        {devicePlatformLabel(device)}
                      </p>
                      <p className="text-xs text-muted-foreground">
                        Added {formatDeviceDate(device.created_at)} · Last used{" "}
                        {formatDeviceDate(device.last_used_at)}
                      </p>
                    </div>
                  </div>
                  {!isRenaming && (
                    <div className="flex shrink-0 gap-2">
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => {
                          setDeviceToRename(device);
                          setRenameValue(device.name);
                        }}
                        data-rename-device={device.id}
                        aria-label={`Rename ${device.name}`}
                      >
                        <Pencil className="size-4" aria-hidden="true" />
                        Rename
                      </Button>
                      <Button
                        variant="outline-destructive"
                        size="sm"
                        onClick={event => {
                          revokeButtonRef.current = event.currentTarget;
                          setDeviceToRevoke(device);
                        }}
                        aria-label={`Revoke ${device.name}`}
                      >
                        Revoke
                      </Button>
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </CardContent>

      <ConfirmDialog
        open={deviceToRevoke !== null}
        onOpenChange={open => {
          if (!open) setDeviceToRevoke(null);
        }}
        title={`Revoke ${deviceToRevoke?.name ?? "device"}?`}
        description="The device is signed out immediately and must pair again to reconnect."
        confirmLabel="Revoke"
        pendingLabel="Revoking..."
        pending={revokeMutation.isPending}
        restoreFocusRef={revokeButtonRef}
        fallbackFocusRef={titleRef}
        onConfirm={() => {
          if (deviceToRevoke) {
            revokeMutation.mutate(deviceToRevoke.id);
          }
        }}
      />
    </Card>
  );
}
