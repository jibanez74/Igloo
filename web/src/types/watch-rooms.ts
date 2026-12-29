import type { components } from "./openapi.gen";

type Schema = components["schemas"];

export type WatchRoomMemberType = Schema["UserSummary"];
export type WatchRoomType = Schema["WatchRoomListItem"];
export type WatchRoomDetailType = Schema["WatchRoomDetail"];
export type WatchRoomInviteUsersResponseType = Schema["InviteUsersData"];
export type CreateWatchRoomRequestType = Schema["CreateWatchRoomRequest"];
export type CreateWatchRoomResponseType = Schema["CreateWatchRoomData"];
export type UpdateWatchRoomMembersRequestType = Schema["UpdateWatchRoomMembersRequest"];
export type UpdateWatchRoomSettingsRequestType = Schema["UpdateWatchRoomSettingsRequest"];
export type LeaveWatchRoomResponseType = Schema["LeaveWatchRoomData"];
export type WatchRoomResponseType = Schema["WatchRoomData"];
export type JoinWatchRoomResponseType = Schema["JoinWatchRoomData"];
export type WatchRoomSettingsType = Schema["WatchRoomSettings"];
export type WatchRoomPlaybackStateType = Schema["WatchRoomPlaybackState"];
export type WatchRoomStreamType = Schema["WatchRoomStream"];
export type WatchRoomServerEventType = Schema["WatchRoomServerEvent"];
