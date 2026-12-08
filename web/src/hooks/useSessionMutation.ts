// The one module allowed to import useMutation: every other mutation goes
// through useSessionMutation (eslint.config.js bans the direct import).
// eslint-disable-next-line no-restricted-imports
import { useMutation } from "@tanstack/react-query";
import type {
  DefaultError,
  MutationFunctionContext,
  UseMutationOptions,
  UseMutationResult,
} from "@tanstack/react-query";
import { sessionEndedSince, sessionStamp } from "@/lib/session";

export type MutationSession = {
  ended: () => boolean;
};

type SessionContext<TOnMutateResult> = {
  session: { session: number };
  result: TOnMutateResult | undefined;
};

export type SessionMutationOptions<
  TData,
  TError,
  TVariables,
  TOnMutateResult,
> = Omit<
  UseMutationOptions<TData, TError, TVariables, TOnMutateResult>,
  "onMutate"
> & {
  onMutate?: (
    variables: TVariables,
    context: MutationFunctionContext,
    session: MutationSession,
  ) => Promise<TOnMutateResult> | TOnMutateResult;
};

// No stamp only when the caller's onMutate threw or rejected: its callbacks
// run unfenced. Current callers can fail only before awaiting.
function endedFor(wrapped: SessionContext<unknown> | undefined) {
  return wrapped !== undefined && sessionEndedSince(wrapped.session);
}

/**
 * An in-flight request still runs its callbacks after sign-out, writing into
 * the next account's cache. These drop once the session ended.
 *
 * An optimistic onMutate must return early when `session.ended()` after its
 * await. A callback that awaits and then toasts, writes or navigates takes
 * `sessionStamp()` at its start and checks `sessionEndedSince` after the
 * await, as must code after `mutateAsync`, which resolves anyway. Per-call
 * `mutate(vars, { onSuccess })` needs no fence: TanStack skips them once the
 * caller unmounts, and sign-out unmounts the shell.
 */
export function useSessionMutation<
  TData = unknown,
  TError = DefaultError,
  TVariables = void,
  TOnMutateResult = unknown,
>({
  onMutate,
  onSuccess,
  onError,
  onSettled,
  ...options
}: SessionMutationOptions<
  TData,
  TError,
  TVariables,
  TOnMutateResult
>): UseMutationResult<
  TData,
  TError,
  TVariables,
  SessionContext<TOnMutateResult>
> {
  return useMutation<TData, TError, TVariables, SessionContext<TOnMutateResult>>({
    ...options,
    onMutate: async (variables, context) => {
      // Before anything awaits, so a sign-out during onMutate counts.
      const session = sessionStamp();
      const result = await onMutate?.(variables, context, {
        ended: () => sessionEndedSince(session),
      });
      return { session, result };
    },
    onSuccess: (data, variables, wrapped, context) => {
      if (endedFor(wrapped)) return;
      return onSuccess?.(data, variables, wrapped.result as TOnMutateResult, context);
    },
    onError: (error, variables, wrapped, context) => {
      if (endedFor(wrapped)) return;
      return onError?.(error, variables, wrapped?.result, context);
    },
    onSettled: (data, error, variables, wrapped, context) => {
      if (endedFor(wrapped)) return;
      return onSettled?.(data, error, variables, wrapped?.result, context);
    },
  });
}
