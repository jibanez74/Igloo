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
import { apiRequest, approveQuickConnect, lookupQuickConnect } from "@/lib/api";
import { MOTION_SETTINGS_SURFACE_CLASS } from "@/lib/constants";
import { devicesQueryOpts } from "@/lib/query-opts";
import { showSuccess, showActionFailed } from "@/lib/toast-helpers";
import { describedBy } from "@/lib/utils";
import { useFocusHandoff } from "@/hooks/useFocusHandoff";
import type { ApiResponseType } from "@/types/api";
import type { DeviceType, DevicesListResponseType, QuickConnectLookupType } from "@/types/devices";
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

type Step =
  | { name: "enter" }
  /** The code the device was looked up by, so that is the one approved. */
  | { name: "confirm"; code: string; device: QuickConnectLookupType }
  /** `knownDeviceIds` is null until the first poll, if the approval could not read them. */
  | {
      name: "waiting";
      device: QuickConnectLookupType;
      knownDeviceIds: number[] | null;
      approvedAt: number;
    }
  /** `connectedName` is null when the device did not show up in time. */
  | { name: "done"; connectedName: string | null };

const ENTER: Step = { name: "enter" };

type ApprovalResult = {
  baselineDeviceIds: number[] | null;
  response: Awaited<ReturnType<typeof approveQuickConnect>>;
};

function getDeviceIds(response: ApiResponseType<DevicesListResponseType>): number[] | null {
  if (response.error || !response.data?.devices) return null;
  return response.data.devices.map(device => device.id);
}

function matchesPendingDevice(device: DeviceType, pendingDevice: QuickConnectLookupType) {
  return (
    device.name === pendingDevice.device_name && device.platform === pendingDevice.platform &&
    device.app_version === pendingDevice.app_version
  );
}

export default function QuickConnectApproveCard() {
  const queryClient = useQueryClient();
  const codeId = useId();
  const codeErrorId = `${codeId}-error`;
  const codeDescriptionId = `${codeId}-description`;
  const [step, setStep] = useState<Step>(ENTER);
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);

  const codeInputRef = useRef<HTMLInputElement | null>(null);
  const stepHeadingRef = useRef<HTMLHeadingElement | null>(null);
  const prevStepRef = useRef<Step["name"]>("enter");
  const enterFormRef = useRef<HTMLFormElement | null>(null);
  const confirmRef = useRef<HTMLDivElement | null>(null);
  useFocusHandoff(enterFormRef, codeInputRef);
  useFocusHandoff(confirmRef, stepHeadingRef, { returns: true });

  useEffect(() => {
    if (prevStepRef.current === step.name) return;
    prevStepRef.current = step.name;

    if (step.name === "enter") {
      codeInputRef.current?.focus();
    } else {
      stepHeadingRef.current?.focus();
    }
  }, [step.name]);

  // A pure in-memory lookup, POST only because the code travels in the body.
  // It changes no server state and no query caches it.
  // Offline both mutations fail at once: waiting would keep the field and Back
  // locked.
  // react-doctor-disable-next-line react-doctor/query-mutation-missing-invalidation
  const lookupMutation = useSessionMutation({
    networkMode: "always",
    mutationFn: (deviceCode: string) => lookupQuickConnect(deviceCode),
    onSuccess: (res, lookedUpCode) => {
      if (res.error) {
        setError(res.status === 404 ? INVALID_CODE_MESSAGE : apiErrorMessage(res, "Couldn’t check that code."));
        return;
      }

      setError(null);
      setStep({ name: "confirm", code: lookedUpCode, device: res.data });
    },
    onError: () => {
      setError("An unexpected error occurred");
    },
  });

  // The poll below refetches the device list at once, so there is nothing left
  // to invalidate.
  // react-doctor-disable-next-line react-doctor/query-mutation-missing-invalidation
  const approveMutation = useSessionMutation({
    networkMode: "always",
    mutationFn: async ({ code: deviceCode }: {
      code: string;
      device: QuickConnectLookupType;
    }): Promise<ApprovalResult> => {
      const session = sessionStamp();
      let baselineDeviceIds: number[] | null;

      try {
        // Not through the query: it would join a refetch that waits for the
        // connection, and its answer can be older than the list DevicesCard shows.
        baselineDeviceIds = getDeviceIds(
          await apiRequest<DevicesListResponseType>("/api/devices"),
        );
      } catch {
        baselineDeviceIds = null;
      }

      // The approval would go out with the next reader's cookie and pair the
      // device to their account.
      if (sessionEndedSince(session)) {
        throw new Error("The session ended before the device was approved.");
      }
      return { baselineDeviceIds, response: await approveQuickConnect(deviceCode) };
    },
    onSuccess: ({ baselineDeviceIds, response: res }, { device }) => {
      if (res.error) {
        // Expired (or raced) between lookup and approval: start over.
        if (res.status === 404) {
          setError(INVALID_CODE_MESSAGE);
          setStep(ENTER);
        } else {
          setError(apiErrorMessage(res, "Couldn’t approve that device."));
        }
        showActionFailed("approve device", res);
        return;
      }

      setError(null);
      setStep({
        name: "waiting",
        device,
        knownDeviceIds: baselineDeviceIds,
        approvedAt: Date.now(),
      });
    },
    onError: () => {
      const message = "An unexpected error occurred";
      setError(message);
      showActionFailed("approve device", message);
    },
  });

  // DevicesCard observes the same key, so its list updates live.
  const waiting = step.name === "waiting";
  const { data: devicesData, dataUpdatedAt } = useQuery({
    ...devicesQueryOpts(),
    enabled: waiting,
    staleTime: 0,
    refetchInterval: waiting ? 2000 : false,
  });

  // A list cached before the approval says nothing about what is new since.
  if (
    step.name === "waiting" &&
    devicesData?.error === false &&
    dataUpdatedAt >= step.approvedAt
  ) {
    const { devices } = devicesData.data;
    const { device: pendingDevice, knownDeviceIds } = step;
    if (knownDeviceIds === null) {
      setStep({ ...step, knownDeviceIds: devices.map(device => device.id) });
    } else {
      const connectedDevice = devices.find(
        device =>
          // One user's own devices: a handful of entries.
          // react-doctor-disable-next-line react-doctor/js-set-map-lookups
          !knownDeviceIds.includes(device.id) &&
          matchesPendingDevice(device, pendingDevice),
      );
      if (connectedDevice) setStep({ name: "done", connectedName: connectedDevice.name });
    }
  }

  const connectedName = step.name === "done" ? step.connectedName : null;
  useEffect(() => {
    if (connectedName) {
      showSuccess("Device connected", `${connectedName} is now signed in.`);
    }
  }, [connectedName]);

  // The device can still finish later, so the list is marked stale.
  useEffect(() => {
    if (!waiting) return;

    const timeout = window.setTimeout(() => {
      setStep({ name: "done", connectedName: null });
      void queryClient.invalidateQueries({ queryKey: devicesQueryOpts().queryKey });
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
      setError("Codes never contain I, L, O, 0 or 1. Check the code on your device.");
      codeInputRef.current?.focus();
      return;
    }

    lookupMutation.mutate(code);
  };

  const handleBack = () => {
    setError(null);
    setStep(ENTER);
  };

  const handleReset = () => {
    setCode("");
    setError(null);
    setStep(ENTER);
  };
  return (
    <Card className={MOTION_SETTINGS_SURFACE_CLASS}>
      <SettingsCardHeader
        icon={MonitorSmartphone}
        title="Quick Connect"
        description="Sign in a TV or mobile app by entering the code it shows you."
      />
      <CardContent className="max-w-2xl">
        {step.name === "enter" && (
          <form ref={enterFormRef} onSubmit={handleSubmit} className="space-y-2" noValidate>
            <Label htmlFor={codeId} tone="muted">Quick Connect code</Label>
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
                // Continue hands it focus while the lookup runs.
                busy={lookupMutation.isPending}
                className="font-mono tracking-widest uppercase placeholder:tracking-normal placeholder:normal-case sm:max-w-48"
                aria-invalid={!!error || undefined}
                aria-describedby={describedBy(codeDescriptionId, error && codeErrorId)}
              />
              <Button
                type="submit"
                disabled={lookupMutation.isPending}
                variant="accent"
                className="w-full sm:w-auto"
              >
                {lookupMutation.isPending ? <Spinner aria-hidden="true" /> : null}
                {lookupMutation.isPending ? "Checking..." : "Continue"}
              </Button>
            </div>
            {error && <FieldError id={codeErrorId}>{error}</FieldError>}
          </form>
        )}
        {step.name === "confirm" && (
          <div ref={confirmRef} className="space-y-3">
            <h3
              ref={stepHeadingRef}
              tabIndex={-1}
              className="text-sm font-medium text-foreground focus:outline-hidden"
            >
              Approve this device?
            </h3>
            <dl className="space-y-1 text-sm">
              <div className="flex gap-2">
                <dt className="text-muted-foreground">Name</dt>
                <dd className="font-medium text-foreground">{step.device.device_name}</dd>
              </div>
              {step.device.platform && (
                <div className="flex gap-2">
                  <dt className="text-muted-foreground">Platform</dt>
                  <dd className="text-foreground">{step.device.platform}</dd>
                </div>
              )}
              {step.device.app_version && (
                <div className="flex gap-2">
                  <dt className="text-muted-foreground">App version</dt>
                  <dd className="text-foreground">{step.device.app_version}</dd>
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
                variant="accent"
                disabled={approveMutation.isPending}
                onClick={() => approveMutation.mutate(step)}
                className="w-full sm:w-auto"
              >
                {approveMutation.isPending ? <Spinner aria-hidden="true" /> : null}
                {approveMutation.isPending ? "Approving..." : "Approve device"}
              </Button>
              {/* An approval on its way cannot be taken back. */}
              <Button
                variant="ghost"
                disabled={approveMutation.isPending}
                onClick={handleBack}
                className="w-full sm:w-auto"
              >
                Back
              </Button>
            </div>
          </div>
        )}
        {step.name === "waiting" && (
          <div role="status" className="space-y-2">
            <h3
              ref={stepHeadingRef}
              tabIndex={-1}
              className="flex items-center gap-2 text-sm font-medium text-foreground focus:outline-hidden"
            >
              <Spinner tone="primary" aria-hidden="true" />
              Waiting for {step.device.device_name} to finish signing in...
            </h3>
            <FieldHint>
              Approved. The device picks up its sign-in the next time it
              checks, usually within a few seconds.
            </FieldHint>
          </div>
        )}
        {step.name === "done" && (
          <div role="status" className="space-y-3">
            <h3
              ref={stepHeadingRef}
              tabIndex={-1}
              className="text-sm font-medium text-foreground focus:outline-hidden"
            >
              {connectedName ? `${connectedName} is connected` : "Device approved"}
            </h3>
            <FieldHint>
              {connectedName
                ? "It now appears under Devices below."
                : "The device should appear under Devices shortly."}
            </FieldHint>
            <Button variant="outline" onClick={handleReset} className="w-full sm:w-auto">
              Pair another device
            </Button>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
