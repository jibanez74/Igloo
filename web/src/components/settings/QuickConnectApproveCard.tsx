import { useEffect, useId, useRef, useState } from "react";
import type { SubmitEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { sessionEndedSince, sessionStamp } from "@/lib/session";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { FieldError, FieldHint } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Spinner } from "@/components/ui/spinner";
import { MonitorSmartphone } from "lucide-react";
import SettingsCardHeader from "@/components/settings/SettingsCardHeader";
import { approveQuickConnect, lookupQuickConnect } from "@/lib/api";
import { MOTION_SETTINGS_SURFACE_CLASS } from "@/lib/constants";
import { devicesQueryOpts } from "@/lib/query-opts";
import { showSuccess, showActionFailed } from "@/lib/toast-helpers";
import { describedBy } from "@/lib/utils";
import { useFocusHandoff } from "@/hooks/useFocusHandoff";
import type { ApiResponseType } from "@/types/api";
import type {
  DeviceType,
  DevicesListResponseType,
  QuickConnectLookupType,
} from "@/types/devices";
import { apiErrorMessage } from "@/lib/is-api-failure";

const CODE_LENGTH = 6;

// The server's alphabet (no I, L, O, 0, 1). Each lookup spends one of ten
// approval attempts per five minutes.
const CODE_PATTERN = /^[ABCDEFGHJKMNPQRSTUVWXYZ2-9]{6}$/;

// Drops what the server drops, plus non-breaking spaces from a copied code;
// anything else is kept so a typo reaches validation.
function normalizeCode(value: string) {
  return value.replace(/[\s-]/g, "").toUpperCase();
}

const WAIT_FOR_DEVICE_MS = 30_000;

// A 404 here always means a wrong or expired code.
const INVALID_CODE_MESSAGE =
  "That code is invalid or has expired. Check the code on your device or request a new one.";

type Step = "enter" | "confirm" | "waiting" | "done";

type ApprovalResult = {
  baselineDeviceIds: number[] | null;
  response: Awaited<ReturnType<typeof approveQuickConnect>>;
};

function getDeviceIds(
  response: ApiResponseType<DevicesListResponseType>,
): number[] | null {
  if (response.error || !response.data?.devices) return null;

  return response.data.devices.map(device => device.id);
}

function matchesPendingDevice(
  device: DeviceType,
  pendingDevice: QuickConnectLookupType | null,
) {
  if (!pendingDevice) return false;

  return (
    device.name === pendingDevice.device_name &&
    device.platform === pendingDevice.platform &&
    device.app_version === pendingDevice.app_version
  );
}

export default function QuickConnectApproveCard() {
  const queryClient = useQueryClient();
  const codeId = useId();
  const codeErrorId = `${codeId}-error`;
  const codeDescriptionId = `${codeId}-description`;
  const [step, setStep] = useState<Step>("enter");
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [pendingDevice, setPendingDevice] =
    useState<QuickConnectLookupType | null>(null);
  const [connectedName, setConnectedName] = useState<string | null>(null);

  // Null until known: the first poll supplies them if the approval could not.
  const [knownDeviceIds, setKnownDeviceIds] = useState<number[] | null>(null);

  const codeInputRef = useRef<HTMLInputElement | null>(null);
  const stepHeadingRef = useRef<HTMLHeadingElement | null>(null);
  const prevStepRef = useRef<Step>("enter");
  const enterFormRef = useRef<HTMLFormElement | null>(null);
  const confirmRef = useRef<HTMLDivElement | null>(null);
  useFocusHandoff(enterFormRef, codeInputRef);
  useFocusHandoff(confirmRef, stepHeadingRef, { returns: true });

  useEffect(() => {
    if (prevStepRef.current === step) return;
    prevStepRef.current = step;

    if (step === "enter") {
      codeInputRef.current?.focus();
    } else {
      stepHeadingRef.current?.focus();
    }
  }, [step]);

  // A pure in-memory lookup, POST only because the code travels in the body.
  // It changes no server state and no query caches it.
  // react-doctor-disable-next-line react-doctor/query-mutation-missing-invalidation
  const lookupMutation = useSessionMutation({
    mutationFn: (deviceCode: string) => lookupQuickConnect(deviceCode),
    onSuccess: res => {
      if (res.error) {
        setError(res.status === 404 ? INVALID_CODE_MESSAGE : apiErrorMessage(res, "Couldn’t check that code."));
        return;
      }

      setError(null);
      setPendingDevice(res.data);
      setStep("confirm");
    },
    onError: () => {
      setError("An unexpected error occurred");
    },
  });

  // The mutationFn refreshes [DEVICES_KEY] itself via query(), and the poll
  // below keeps it current, so there is nothing left to invalidate.
  // react-doctor-disable-next-line react-doctor/query-mutation-missing-invalidation
  const approveMutation = useSessionMutation({
    mutationFn: async (deviceCode: string): Promise<ApprovalResult> => {
      const session = sessionStamp();
      let baselineDeviceIds: number[] | null;

      try {
        baselineDeviceIds = getDeviceIds(
          await queryClient.query({
            ...devicesQueryOpts(),
            staleTime: 0,
          }),
        );
      } catch {
        baselineDeviceIds = null;
      }

      // The approval would go out with the next reader's cookie and pair the
      // device to their account.
      if (sessionEndedSince(session)) {
        throw new Error("The session ended before the device was approved.");
      }

      return {
        baselineDeviceIds,
        response: await approveQuickConnect(deviceCode),
      };
    },
    onSuccess: ({ baselineDeviceIds, response: res }) => {
      if (res.error) {
        // Expired (or raced) between lookup and approval: start over.
        if (res.status === 404) {
          setError(INVALID_CODE_MESSAGE);
          setStep("enter");
        } else {
          setError(apiErrorMessage(res, "Couldn’t approve that device."));
        }
        showActionFailed("approve device", res);
        return;
      }

      setError(null);
      setKnownDeviceIds(baselineDeviceIds);
      setStep("waiting");
    },
    onError: () => {
      const message = "An unexpected error occurred";
      setError(message);
      showActionFailed("approve device", message);
    },
  });

  // DevicesCard observes the same key, so its list updates live.
  const waiting = step === "waiting";
  const { data: devicesData } = useQuery({
    ...devicesQueryOpts(),
    enabled: waiting,
    staleTime: 0,
    refetchInterval: waiting ? 2000 : false,
  });
  const polledDevices =
    waiting && devicesData?.error === false ? devicesData.data.devices : null;

  if (polledDevices && knownDeviceIds === null) {
    setKnownDeviceIds(polledDevices.map(device => device.id));
  }
  const connectedDevice =
    polledDevices && knownDeviceIds
      ? polledDevices.find(
          device =>
            // One user's own devices: a handful of entries.
            // react-doctor-disable-next-line react-doctor/js-set-map-lookups
            !knownDeviceIds.includes(device.id) &&
            matchesPendingDevice(device, pendingDevice),
        )
      : undefined;
  if (connectedDevice) {
    setConnectedName(connectedDevice.name);
    setStep("done");
  }

  useEffect(() => {
    if (step === "done" && connectedName) {
      showSuccess("Device connected", `${connectedName} is now signed in.`);
    }
  }, [step, connectedName]);

  // The device can still finish later, so the list is marked stale.
  useEffect(() => {
    if (!waiting) return;

    const timeout = window.setTimeout(() => {
      setConnectedName(null);
      setStep("done");
      void queryClient.invalidateQueries({
        queryKey: devicesQueryOpts().queryKey,
      });
    }, WAIT_FOR_DEVICE_MS);

    return () => window.clearTimeout(timeout);
  }, [waiting, queryClient]);

  const handleSubmit = (event: SubmitEvent<HTMLFormElement>) => {
    event.preventDefault();

    if (code.length !== CODE_LENGTH) {
      setError(`Enter the ${CODE_LENGTH}-character code shown on your device.`);
      codeInputRef.current?.focus();
      return;
    }

    if (!CODE_PATTERN.test(code)) {
      setError(
        "Codes never contain I, L, O, 0 or 1. Check the code on your device.",
      );
      codeInputRef.current?.focus();
      return;
    }

    lookupMutation.mutate(code);
  };

  const handleBack = () => {
    setPendingDevice(null);
    setError(null);
    setStep("enter");
  };

  const handleReset = () => {
    setCode("");
    setPendingDevice(null);
    setKnownDeviceIds(null);
    setConnectedName(null);
    setError(null);
    setStep("enter");
  };

  return (
    <Card className={MOTION_SETTINGS_SURFACE_CLASS}>
      <SettingsCardHeader
        icon={MonitorSmartphone}
        title="Quick Connect"
        description="Sign in a TV or mobile app by entering the code it shows you."
      />
      <CardContent className="max-w-2xl">
        {step === "enter" && (
          <form
            ref={enterFormRef}
            onSubmit={handleSubmit}
            className="space-y-2"
            noValidate
          >
            <Label htmlFor={codeId} tone="muted">
              Quick Connect code
            </Label>
            <FieldHint id={codeDescriptionId}>
              {CODE_LENGTH} characters, never containing I, L, O, 0 or 1.
              You&apos;ll see which device is asking before it gets signed in.
            </FieldHint>
            <div className="flex flex-col gap-2 sm:flex-row">
              <Input
                ref={codeInputRef}
                id={codeId}
                value={code}
                onChange={e => {
                  setCode(normalizeCode(e.target.value));
                  setError(null);
                }}
                autoComplete="off"
                autoCapitalize="characters"
                spellCheck={false}
                placeholder="e.g. XK4T7P"
                variant="outline"
                className="font-mono tracking-widest uppercase placeholder:tracking-normal placeholder:normal-case sm:max-w-48"
                aria-invalid={!!error || undefined}
                aria-describedby={describedBy(
                  codeDescriptionId,
                  error && codeErrorId,
                )}
              />
              <Button
                type="submit"
                disabled={lookupMutation.isPending}
                variant="accent"
                className="w-full sm:w-auto"
              >
                {lookupMutation.isPending ? (
                  <Spinner aria-hidden="true" />
                ) : null}
                {lookupMutation.isPending ? "Checking..." : "Continue"}
              </Button>
            </div>
            {error && <FieldError id={codeErrorId}>{error}</FieldError>}
          </form>
        )}

        {step === "confirm" && pendingDevice && (
          <div ref={confirmRef} className="space-y-3">
            <h3
              ref={stepHeadingRef}
              tabIndex={-1}
              className="text-sm font-medium text-foreground outline-hidden"
            >
              Approve this device?
            </h3>
            <dl className="space-y-1 text-sm">
              <div className="flex gap-2">
                <dt className="text-muted-foreground">Name</dt>
                <dd className="font-medium text-foreground">
                  {pendingDevice.device_name}
                </dd>
              </div>
              {pendingDevice.platform && (
                <div className="flex gap-2">
                  <dt className="text-muted-foreground">Platform</dt>
                  <dd className="text-foreground">{pendingDevice.platform}</dd>
                </div>
              )}
              {pendingDevice.app_version && (
                <div className="flex gap-2">
                  <dt className="text-muted-foreground">App version</dt>
                  <dd className="text-foreground">
                    {pendingDevice.app_version}
                  </dd>
                </div>
              )}
            </dl>
            <FieldHint>
              The device gets signed in to your account and appears under
              Devices below.
            </FieldHint>
            {error && <FieldError>{error}</FieldError>}
            <div className="flex flex-col gap-2 sm:flex-row">
              <Button
                type="button"
                variant="accent"
                disabled={approveMutation.isPending}
                onClick={() => approveMutation.mutate(code)}
                className="w-full sm:w-auto"
              >
                {approveMutation.isPending ? (
                  <Spinner aria-hidden="true" />
                ) : null}
                {approveMutation.isPending ? "Approving..." : "Approve device"}
              </Button>
              <Button
                type="button"
                variant="ghost"
                onClick={handleBack}
                className="w-full sm:w-auto"
              >
                Back
              </Button>
            </div>
          </div>
        )}

        {step === "waiting" && (
          <div role="status" className="space-y-2">
            <h3
              ref={stepHeadingRef}
              tabIndex={-1}
              className="flex items-center gap-2 text-sm font-medium text-foreground outline-hidden"
            >
              <Spinner tone="primary" aria-hidden="true" />
              Waiting for {pendingDevice?.device_name ?? "the device"} to
              finish signing in...
            </h3>
            <FieldHint>
              Approved. The device picks up its sign-in the next time it
              checks, usually within a few seconds.
            </FieldHint>
          </div>
        )}

        {step === "done" && (
          <div role="status" className="space-y-3">
            <h3
              ref={stepHeadingRef}
              tabIndex={-1}
              className="text-sm font-medium text-foreground outline-hidden"
            >
              {connectedName
                ? `${connectedName} is connected`
                : "Device approved"}
            </h3>
            <FieldHint>
              {connectedName
                ? "It now appears under Devices below."
                : "The device should appear under Devices shortly."}
            </FieldHint>
            <Button
              type="button"
              variant="outline"
              onClick={handleReset}
              className="w-full sm:w-auto"
            >
              Pair another device
            </Button>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
