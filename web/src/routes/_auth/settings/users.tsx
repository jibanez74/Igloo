import { createFileRoute, Link } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { useId, useRef, useState } from "react";
import type { SubmitEvent } from "react";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { Button, buttonVariants } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { FieldError, TextField } from "@/components/ui/field";
import { Label } from "@/components/ui/label";
import { Spinner } from "@/components/ui/spinner";
import SettingsCardHeader from "@/components/settings/SettingsCardHeader";
import SettingsPage from "@/components/settings/SettingsPage";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Avatar, AvatarImage, AvatarFallback } from "@/components/ui/avatar";
import { Users, UserPlus, Pencil, Trash2, KeyRound, ShieldCheck, ShieldOff } from "lucide-react";
import {
  adminUsersQueryOpts,
  authUserQueryOpts,
  watchRoomInviteUsersQueryOpts,
} from "@/lib/query-opts";
import {
  USER_EMAIL_MAX_LENGTH,
  MOTION_SETTINGS_SURFACE_CLASS,
  USER_NAME_MAX_LENGTH,
} from "@/lib/constants";
import {
  adminCreateUser,
  adminUpdateUser,
  adminDeleteUser,
  adminResetUserPassword,
} from "@/lib/api";
import {
  isValidEmail,
  PASSWORD_HINT,
  passwordRuleError,
} from "@/lib/form-validation";
import { cn, codePointLength, getInitials } from "@/lib/utils";
import { showSuccess, showActionFailed } from "@/lib/toast-helpers";
import type { AdminUserType } from "@/types/user";
import type { ApiFailureType } from "@/types/api";
import { useDialogFocusRestore } from "@/hooks/useDialogFocusRestore";
import { routeHead } from "@/lib/route-head";
import { apiErrorMessage } from "@/lib/is-api-failure";

const USERS_SETTINGS_HEAD = routeHead("User Management");
export const Route = createFileRoute("/_auth/settings/users")({
  head: () => USERS_SETTINGS_HEAD,
  component: UsersSettings,
});

type DialogState =
  | { type: "none" }
  | { type: "create" }
  | { type: "edit"; user: AdminUserType }
  | { type: "delete"; user: AdminUserType }
  | { type: "reset-password"; user: AdminUserType };

type UserFormErrorField = "name" | "email" | "password" | "confirmPassword" | "form";
type UserFormErrors = Partial<Record<UserFormErrorField, string>>;
type DialogCloseAutoFocusHandler = (event: Event) => void;
type UserFormData = { name: string; email: string; is_admin: boolean };

function hasDuplicateEmail(
  users: AdminUserType[],
  email: string,
  ignoredUserId?: number,
) {
  const normalizedEmail = email.trim().toLowerCase();
  return users.some(user => {
    if (ignoredUserId !== undefined && user.id === ignoredUserId) {
      return false;
    }
    return user.email.trim().toLowerCase() === normalizedEmail;
  });
}

// Inputs are already trimmed; `ignoredUserId` skips the edited user.
function validateNameEmail(
  users: AdminUserType[],
  name: string,
  email: string,
  ignoredUserId?: number,
): UserFormErrors {
  const errors: UserFormErrors = {};

  if (name === "") {
    errors.name = "Name is required.";
  } else if (codePointLength(name) > USER_NAME_MAX_LENGTH) {
    errors.name = `Name must be ${USER_NAME_MAX_LENGTH} characters or less.`;
  }

  if (email === "") {
    errors.email = "Email is required.";
  } else if (!isValidEmail(email)) {
    errors.email = "Enter a valid email address.";
  } else if (codePointLength(email) > USER_EMAIL_MAX_LENGTH) {
    errors.email = `Email must be ${USER_EMAIL_MAX_LENGTH} characters or less.`;
  } else if (hasDuplicateEmail(users, email, ignoredUserId)) {
    errors.email = "A user with that email already exists.";
  }

  return errors;
}

function UsersSettings() {
  const queryClient = useQueryClient();
  const { data: usersData, isLoading } = useQuery(adminUsersQueryOpts());
  const { data: authData } = useQuery(authUserQueryOpts());

  const [dialog, setDialog] = useState<DialogState>({ type: "none" });
  const [dialogError, setDialogError] = useState("");
  const addUserButtonRef = useRef<HTMLButtonElement | null>(null);
  const {
    setRestoreFocusTarget,
    restoreFocus,
    onCloseAutoFocus: handleDialogCloseAutoFocus,
  } = useDialogFocusRestore({ fallbackRef: addUserButtonRef });

  const authResolved = authData?.error === false && !!authData.data?.user?.id;
  const currentUserId =
    authData?.error === false ? authData.data?.user?.id : undefined;

  const users: AdminUserType[] =
    usersData?.error === false ? (usersData.data?.users ?? []) : [];

  const openDialog = (nextDialog: DialogState, restoreTarget: HTMLElement) => {
    setDialogError("");
    setRestoreFocusTarget(restoreTarget);
    setDialog(nextDialog);
  };

  const closeDialog = () => {
    setDialog({ type: "none" });
    setDialogError("");
    restoreFocus();
  };

  // Both the admin list and the watch-room invite list show every user.
  const refreshUserLists = () => {
    void queryClient.invalidateQueries({
      queryKey: adminUsersQueryOpts().queryKey,
    });
    void queryClient.invalidateQueries({
      queryKey: watchRoomInviteUsersQueryOpts().queryKey,
    });
  };

  // What every dialog's mutation does with its answer. `applied` runs
  // between the toast and the close.
  const dialogOutcome = <TVariables,>(
    action: string,
    refused: string,
    success: string,
    applied?: (variables: TVariables) => void,
  ) => ({
    onSuccess: (res: ApiFailureType | { error: false }, variables: TVariables) => {
      if (res.error) {
        setDialogError(apiErrorMessage(res, refused));
        showActionFailed(action, res);
        return;
      }
      showSuccess(success);
      applied?.(variables);
      closeDialog();
    },
    onError: () => {
      const message = "An unexpected error occurred";
      setDialogError(message);
      showActionFailed(action, message);
    },
  });

  const createMutation = useSessionMutation({
    mutationFn: adminCreateUser,
    ...dialogOutcome(
      "create user", "Couldn’t create the user.", "User created successfully", refreshUserLists,
    ),
  });

  const updateMutation = useSessionMutation({
    mutationFn: ({ id, data }: { id: number; data: UserFormData }) => adminUpdateUser(id, data),
    ...dialogOutcome(
      "update user", "Couldn’t save the user.", "User updated successfully", refreshUserLists,
    ),
  });

  const deleteMutation = useSessionMutation({
    mutationFn: adminDeleteUser,
    ...dialogOutcome(
      "delete user", "Couldn’t delete the user.", "User deleted successfully", (id: number) => {
        // Now, not at the refetch: focus must not return to a row that is
        // going away.
        queryClient.setQueryData(adminUsersQueryOpts().queryKey, current =>
          current?.error === false
            ? {
                ...current,
                data: {
                  ...current.data,
                  users: current.data.users.filter(user => user.id !== id),
                },
              }
            : current,
        );
        refreshUserLists();
      },
    ),
  });

  // An admin password reset changes nothing either user list renders,
  // which is why it is the only mutation here without an invalidate.
  // react-doctor-disable-next-line react-doctor/query-mutation-missing-invalidation
  const resetPasswordMutation = useSessionMutation({
    mutationFn: ({ id, password }: { id: number; password: string }) =>
      adminResetUserPassword(id, password),
    ...dialogOutcome(
      "reset password", "Couldn’t reset the password.", "Password reset successfully",
    ),
  });

  const dialogProps = {
    onClose: closeDialog,
    serverError: dialogError,
    onClearServerError: () => setDialogError(""),
    onCloseAutoFocus: handleDialogCloseAutoFocus,
  };

  return (
    <SettingsPage>
      <Card className={MOTION_SETTINGS_SURFACE_CLASS}>
        <SettingsCardHeader
          icon={Users}
          title="User management"
          description="Create, edit, and remove user accounts."
          action={
            <Button
              ref={addUserButtonRef}
              variant="accent"
              onClick={event =>
                openDialog({ type: "create" }, event.currentTarget)
              }
              className="w-full shrink-0 sm:w-auto"
            >
              <UserPlus className="size-4" aria-hidden="true" />
              Add user
            </Button>
          }
        />

        <CardContent>
          {isLoading && (
            <p
              role="status"
              className="flex items-center gap-3 text-sm text-muted-foreground"
            >
              <Spinner tone="primary" aria-hidden="true" />
              Loading users...
            </p>
          )}

          {!isLoading && usersData?.error && (
            <Alert>
              {apiErrorMessage(usersData, "Couldn’t load users.")}
            </Alert>
          )}

          {!isLoading && !usersData?.error && users.length === 0 && (
            <p className="text-sm text-muted-foreground">No users found.</p>
          )}

          {!isLoading && users.length > 0 && (
            <ul className="divide-y divide-border/50" role="list" aria-label="User list">
              {users.map(user => (
                <li key={user.id} className="flex flex-col gap-3 py-4 sm:flex-row sm:items-center sm:gap-4">
                  <div className="flex min-w-0 items-center gap-3 sm:flex-1">
                    <Avatar className="size-10 shrink-0">
                      {user.avatar && (
                        <AvatarImage src={user.avatar} alt={user.name} />
                      )}
                      <AvatarFallback className="bg-primary/10 text-primary">
                        {getInitials(user.name)}
                      </AvatarFallback>
                    </Avatar>

                    <div className="min-w-0 flex-1">
                      <p className="truncate text-sm font-medium text-foreground">
                        {user.name}
                        {authResolved && user.id === currentUserId && (
                          <span className="ml-2 text-xs text-muted-foreground">(you)</span>
                        )}
                      </p>
                      <p className="truncate text-xs text-muted-foreground">{user.email}</p>
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-3 sm:shrink-0 sm:justify-end">
                    <div className="shrink-0">
                      {user.is_admin ? (
                        <Badge variant="tinted" size="sm">
                          <ShieldCheck className="size-3" aria-hidden="true" />
                          Admin
                        </Badge>
                      ) : (
                        <Badge variant="outline" size="sm">
                          <ShieldOff className="size-3" aria-hidden="true" />
                          User
                        </Badge>
                      )}
                    </div>

                    <div className="flex shrink-0 items-center gap-2">
                      {authResolved && user.id === currentUserId ? (
                        <Link
                          to="/settings/account"
                          className={cn(
                            buttonVariants({ variant: "ghost", size: "sm" }),
                            "text-xs text-muted-foreground hover:text-primary",
                          )}
                        >
                          Account settings
                        </Link>
                      ) : (
                        <>
                          <Button
                            variant="ghost-muted"
                            size="icon"
                            onClick={event =>
                              openDialog(
                                { type: "reset-password", user },
                                event.currentTarget,
                              )
                            }
                            aria-label={`Reset password for ${user.name}`}
                          >
                            <KeyRound className="size-4" aria-hidden="true" />
                          </Button>
                          <Button
                            variant="ghost-muted"
                            size="icon"
                            onClick={event =>
                              openDialog({ type: "edit", user }, event.currentTarget)
                            }
                            aria-label={`Edit ${user.name}`}
                          >
                            <Pencil className="size-4" aria-hidden="true" />
                          </Button>
                          <Button
                            variant="ghost-destructive"
                            size="icon"
                            onClick={event =>
                              openDialog({ type: "delete", user }, event.currentTarget)
                            }
                            aria-label={`Delete ${user.name}`}
                          >
                            <Trash2 className="size-4" aria-hidden="true" />
                          </Button>
                        </>
                      )}
                    </div>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>

      {dialog.type === "create" && (
        <UserFormDialog
          users={users}
          onSubmit={(data, password) => createMutation.mutate({ ...data, password })}
          isPending={createMutation.isPending}
          {...dialogProps}
        />
      )}

      {dialog.type === "edit" && (
        <UserFormDialog
          key={dialog.user.id}
          user={dialog.user}
          users={users}
          onSubmit={data => updateMutation.mutate({ id: dialog.user.id, data })}
          isPending={updateMutation.isPending}
          {...dialogProps}
        />
      )}

      {dialog.type === "delete" && (
        <DeleteUserDialog
          user={dialog.user}
          onConfirm={() => deleteMutation.mutate(dialog.user.id)}
          isPending={deleteMutation.isPending}
          {...dialogProps}
        />
      )}

      {dialog.type === "reset-password" && (
        <ResetPasswordDialog
          user={dialog.user}
          onSubmit={password => resetPasswordMutation.mutate({ id: dialog.user.id, password })}
          isPending={resetPasswordMutation.isPending}
          {...dialogProps}
        />
      )}
    </SettingsPage>
  );
}

type UserDialogProps = {
  onClose: () => void;
  isPending: boolean;
  serverError: string;
  onClearServerError: () => void;
  onCloseAutoFocus: DialogCloseAutoFocusHandler;
};

const USER_DIALOG_COPY = {
  create: {
    title: "Add user",
    adminLabel: "Grant admin privileges",
    pending: "Creating...",
    submit: "Create user",
  },
  edit: {
    title: "Edit user",
    adminLabel: "Admin privileges",
    pending: "Saving...",
    submit: "Save changes",
  },
};

type UserFormDialogProps = UserDialogProps & {
  /** The user being edited; absent to create one, which also asks a password. */
  user?: AdminUserType;
  users: AdminUserType[];
  onSubmit: (data: UserFormData, password: string) => void;
};

function UserFormDialog({
  user,
  users,
  onClose,
  onSubmit,
  isPending,
  serverError,
  onClearServerError,
  onCloseAutoFocus,
}: UserFormDialogProps) {
  const [name, setName] = useState(user?.name ?? "");
  const [email, setEmail] = useState(user?.email ?? "");
  const [password, setPassword] = useState("");
  const [isAdmin, setIsAdmin] = useState(user?.is_admin ?? false);
  const [errors, setErrors] = useState<UserFormErrors>({});
  const nameId = useId();
  const emailId = useId();
  const isAdminId = useId();
  const passwordId = useId();
  const copy = USER_DIALOG_COPY[user ? "edit" : "create"];

  const handleSubmit = (e: SubmitEvent) => {
    e.preventDefault();
    const trimmedName = name.trim();
    const trimmedEmail = email.trim();
    const nextErrors = validateNameEmail(users, trimmedName, trimmedEmail, user?.id);

    const passwordRule = user ? null : passwordRuleError(password);
    if (passwordRule) {
      nextErrors.password = passwordRule;
    }

    if (Object.keys(nextErrors).length > 0) {
      setErrors(nextErrors);
      if (nextErrors.name) {
        document.getElementById(nameId)?.focus();
      } else if (nextErrors.email) {
        document.getElementById(emailId)?.focus();
      } else {
        document.getElementById(passwordId)?.focus();
      }
      return;
    }

    setErrors({});
    onClearServerError();
    onSubmit({ name: trimmedName, email: trimmedEmail, is_admin: isAdmin }, password);
  };

  return (
    <Dialog open onOpenChange={open => { if (!open) onClose(); }}>
      <DialogContent
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <DialogHeader>
          <DialogTitle>{copy.title}</DialogTitle>
          <DialogDescription>
            {user ? <>Update account information for {user.name}.</> : "Create a new user account."}
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} noValidate className="space-y-4 py-2">
          <TextField
            id={nameId}
            label="Name"
            error={errors.name}
            name="name"
            value={name}
            onChange={e => {
              setName(e.target.value);
              setErrors(current => ({ ...current, name: undefined }));
              onClearServerError();
            }}
            required
            aria-required="true"
            variant="glass"
          />

          <TextField
            id={emailId}
            label="Email"
            error={errors.email}
            name="email"
            type="email"
            value={email}
            onChange={e => {
              setEmail(e.target.value);
              setErrors(current => ({ ...current, email: undefined }));
              onClearServerError();
            }}
            placeholder="user@example.com"
            maxLength={USER_EMAIL_MAX_LENGTH}
            required
            aria-required="true"
            variant="glass"
          />

          {!user && (
            <TextField
              id={passwordId}
              label="Password"
              hint={PASSWORD_HINT}
              error={errors.password}
              name="password"
              type="password"
              value={password}
              onChange={e => {
                setPassword(e.target.value);
                setErrors(current => ({ ...current, password: undefined }));
                onClearServerError();
              }}
              required
              aria-required="true"
              variant="glass"
            />
          )}

          <div className="flex items-center gap-3">
            <Checkbox
              id={isAdminId}
              checked={isAdmin}
              onCheckedChange={checked => setIsAdmin(checked === true)}
            />
            <Label
              htmlFor={isAdminId}
              tone="muted"
              className="mb-0 cursor-pointer"
            >
              {copy.adminLabel}
            </Label>
          </div>

          {serverError && (
            <FieldError>{serverError}</FieldError>
          )}

          <DialogFooter className="pt-2">
            <Button type="button" variant="outline" onClick={onClose} disabled={isPending}>
              Cancel
            </Button>
            <Button type="submit" variant="accent" disabled={isPending}>
              {isPending ? <Spinner aria-hidden="true" /> : null}
              {isPending ? copy.pending : copy.submit}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

type DeleteUserDialogProps = UserDialogProps & {
  user: AdminUserType;
  onConfirm: () => void;
};

function DeleteUserDialog({
  user,
  onClose,
  onConfirm,
  isPending,
  serverError,
  onClearServerError,
  onCloseAutoFocus,
}: DeleteUserDialogProps) {
  const [confirmText, setConfirmText] = useState("");
  const confirmId = useId();
  const invalid = confirmText.length > 0 && confirmText !== "DELETE";

  return (
    <Dialog open onOpenChange={open => { if (!open) onClose(); }}>
      <DialogContent
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <DialogHeader>
          <DialogTitle tone="destructive">Delete user</DialogTitle>
          <DialogDescription>
            This will permanently delete <strong className="text-foreground">{user.name}</strong> ({user.email}).
            This action cannot be undone.
          </DialogDescription>
        </DialogHeader>

        {/* A form, so Enter confirms once DELETE is typed. */}
        <form
          noValidate
          className="space-y-4 py-2"
          onSubmit={event => {
            event.preventDefault();
            if (confirmText !== "DELETE") return;
            onClearServerError();
            onConfirm();
          }}
        >
          <TextField
            id={confirmId}
            label={
              <>
                Type <span className="font-mono font-bold">DELETE</span> to confirm
              </>
            }
            error={invalid ? "Type DELETE exactly, in capital letters." : undefined}
            value={confirmText}
            onChange={e => {
              setConfirmText(e.target.value);
              onClearServerError();
            }}
            variant="glass"
            className="font-mono"
          />

        {serverError && <FieldError>{serverError}</FieldError>}

        <DialogFooter className="pt-2">
          <Button
            type="button"
            variant="outline"
            onClick={onClose}
            disabled={isPending}
          >
            Cancel
          </Button>
          <Button
            type="submit"
            variant="destructive"
            disabled={isPending || confirmText !== "DELETE"}
          >
            {isPending ? <Spinner aria-hidden="true" /> : null}
            {isPending ? "Deleting..." : "Delete user"}
          </Button>
        </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

type ResetPasswordDialogProps = UserDialogProps & {
  user: AdminUserType;
  onSubmit: (password: string) => void;
};

function ResetPasswordDialog({
  user,
  onClose,
  onSubmit,
  isPending,
  serverError,
  onClearServerError,
  onCloseAutoFocus,
}: ResetPasswordDialogProps) {
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [errors, setErrors] = useState<UserFormErrors>({});
  const passwordId = useId();
  const confirmPasswordId = useId();

  const handleSubmit = (e: SubmitEvent) => {
    e.preventDefault();
    const nextErrors: UserFormErrors = {};

    const passwordRule = passwordRuleError(password);
    if (passwordRule) {
      nextErrors.password = passwordRule;
    }

    if (password !== confirmPassword) {
      nextErrors.confirmPassword = "Passwords do not match.";
    }

    if (Object.keys(nextErrors).length > 0) {
      setErrors(nextErrors);
      if (nextErrors.password) {
        document.getElementById(passwordId)?.focus();
      } else {
        document.getElementById(confirmPasswordId)?.focus();
      }
      return;
    }

    setErrors({});
    onClearServerError();
    onSubmit(password);
  };

  const mismatch = confirmPassword.length > 0 && password !== confirmPassword;
  const passwordRule = passwordRuleError(password);
  const passwordError =
    errors.password ?? (password.length > 0 ? passwordRule : null) ?? undefined;
  const confirmPasswordError =
    errors.confirmPassword ?? (mismatch ? "Passwords do not match." : undefined);
  const resetDisabled =
    isPending ||
    passwordRule !== null ||
    mismatch;

  return (
    <Dialog open onOpenChange={open => { if (!open) onClose(); }}>
      <DialogContent
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <DialogHeader>
          <DialogTitle>Reset password</DialogTitle>
          <DialogDescription>
            Set a new password for <strong className="text-foreground">{user.name}</strong>.
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} noValidate className="space-y-4 py-2">
          <TextField
            id={passwordId}
            label="New password"
            hint={PASSWORD_HINT}
            error={passwordError}
            name="password"
            type="password"
            value={password}
            onChange={e => {
              setPassword(e.target.value);
              setErrors(current => ({ ...current, password: undefined }));
              onClearServerError();
            }}
            required
            aria-required="true"
            variant="glass"
          />

          <TextField
            id={confirmPasswordId}
            label="Confirm new password"
            error={confirmPasswordError}
            name="confirmPassword"
            type="password"
            value={confirmPassword}
            onChange={e => {
              setConfirmPassword(e.target.value);
              setErrors(current => ({
                ...current,
                confirmPassword: undefined,
              }));
              onClearServerError();
            }}
            required
            aria-required="true"
            variant="glass"
          />

          {serverError && (
            <FieldError>{serverError}</FieldError>
          )}

          <DialogFooter className="pt-2">
            <Button type="button" variant="outline" onClick={onClose} disabled={isPending}>
              Cancel
            </Button>
            <Button
              type="submit"
              variant="accent"
              disabled={resetDisabled}
            >
              {isPending ? <Spinner aria-hidden="true" /> : null}
              {isPending ? "Resetting..." : "Reset password"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
