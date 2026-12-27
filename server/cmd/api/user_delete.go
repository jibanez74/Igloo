package main

import (
	"context"
	"errors"
	"net/http"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

// Cookie session only, like other account changes a stolen device token must
// not reach.
func (app *Application) DeleteUserAccount(w http.ResponseWriter, r *http.Request) {
	userID, ok := app.requireSessionUserID(w, r)
	if !ok {
		return
	}

	user, err := app.Queries.GetUser(r.Context(), userID)
	if err != nil {
		app.userLookupFailed(w, err, "failed to fetch user for deletion", userID)
		return
	}

	if user.IsAdmin {
		helpers.ErrorJSON(w, errors.New("admin accounts cannot be deleted"), http.StatusForbidden)
		return
	}

	rooms, err := app.deleteUserWithRooms(r.Context(), userID)
	if err != nil {
		app.serverError(w, err, "failed to delete user", internalServerErrorMessage, "user_id", userID)
		return
	}

	app.cleanupDeletedUser(r.Context(), user, rooms)

	err = app.SessionManager.Destroy(r.Context())
	if err != nil {
		app.Logger.Error("failed to destroy session after account deletion", "error", err)
	}

	app.Logger.Info("user account deleted", "user_id", userID, "email", user.Email)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Account deleted successfully"})
}

type deletedUserRooms struct {
	owned  []int64
	joined []int64
}

func (app *Application) deleteUserWithRooms(ctx context.Context, userID int64) (deletedUserRooms, error) {
	var rooms deletedUserRooms
	err := app.inTx(ctx, func(qtx *database.Queries) error {
		var err error
		rooms, err = listDeletedUserRooms(ctx, qtx, userID)
		if err != nil {
			return err
		}
		return qtx.DeleteUser(ctx, userID)
	})
	return rooms, err
}

func listDeletedUserRooms(ctx context.Context, qtx *database.Queries, userID int64) (deletedUserRooms, error) {
	owned, err := qtx.ListWatchRoomIDsByOwnerID(ctx, userID)
	if err != nil {
		return deletedUserRooms{}, err
	}
	joined, err := qtx.ListWatchRoomIDsByMemberID(ctx, userID)
	if err != nil {
		return deletedUserRooms{}, err
	}
	return deletedUserRooms{owned: owned, joined: joined}, nil
}

// Owned rooms are gone by cascade: members get room_deleted and each room's HLS
// session is torn down here, since nothing else would stop it before its
// 30-minute idle expiry. Rooms the user was only invited to announce the new
// member list. Runs after the delete committed, on the user row read before it.
func (app *Application) cleanupDeletedUser(ctx context.Context, user database.User, rooms deletedUserRooms) {
	// Committed: a client hanging up must not cancel the member-list read the
	// announcements need.
	ctx = context.WithoutCancel(ctx)
	app.invalidateDeletedWatchRooms(rooms.owned)
	for _, roomID := range rooms.owned {
		app.HLS.stopRoom(roomID)
	}
	for _, roomID := range rooms.joined {
		app.WatchRoomAuthCache.invalidateRoom(roomID)
		app.announceWatchRoomMembers(ctx, roomID)
	}
	app.forgetDeletedSessionUser(user.ID)
	app.HLS.stopOwner(user.ID)
	app.forgetUserDevices(user.ID)
	if user.Avatar.Valid {
		app.deleteUploadedAvatar(user.ID, user.Avatar.String)
	}
}
