import { useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Film, LogOut, Trash2, UserPen, Users } from "lucide-react";
import {
  CARD_FOCUS_WITHIN_RING_CLASS,
  CARD_SURFACE_CLASS,
  CARD_MEDIA_HOVER_CLASS,
  TMDB_POSTER_SIZE,
} from "@/lib/constants";
import { pluralize } from "@/lib/format";
import { getMediaImageUrl } from "@/lib/media-image-url";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { Button, buttonVariants } from "@/components/ui/button";
import DeleteWatchRoomDialog from "@/components/watch-room/DeleteWatchRoomDialog";
import EditWatchRoomMembersDialog from "@/components/watch-room/EditWatchRoomMembersDialog";
import LeaveWatchRoomDialog from "@/components/watch-room/LeaveWatchRoomDialog";
import { cn, getInitials } from "@/lib/utils";
import type { WatchRoomType } from "@/types/watch-rooms";

type Props = {
  room: WatchRoomType;
};

// Avatar stack and text summary have separate limits so the card stays compact.
const WATCH_ROOM_MEMBER_AVATAR_LIMIT = 4;
const WATCH_ROOM_MEMBER_NAME_LIMIT = 3;

export default function WatchRoomCard({ room }: Props) {
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [editOpen, setEditOpen] = useState(false);
  const [leaveOpen, setLeaveOpen] = useState(false);
  const closeRoomButtonRef = useRef<HTMLButtonElement | null>(null);
  const editButtonRef = useRef<HTMLButtonElement | null>(null);
  const leaveButtonRef = useRef<HTMLButtonElement | null>(null);

  const posterUrl = buildTmdbImageUrl(room.movie_poster, TMDB_POSTER_SIZE);

  const shownMembers = room.members.slice(0, WATCH_ROOM_MEMBER_AVATAR_LIMIT);
  const overflow = room.members.length - WATCH_ROOM_MEMBER_AVATAR_LIMIT;
  const memberNames = room.members.map(member => member.name);
  const displayedMemberNames = memberNames
    .slice(0, WATCH_ROOM_MEMBER_NAME_LIMIT)
    .join(", ");
  const remainingMemberCount =
    memberNames.length - WATCH_ROOM_MEMBER_NAME_LIMIT;
  const membersSummary =
    memberNames.length <= WATCH_ROOM_MEMBER_NAME_LIMIT
      ? displayedMemberNames
      : `${displayedMemberNames}, +${remainingMemberCount} more`;

  return (
    <article
      className={cn(
        CARD_SURFACE_CLASS,
        CARD_FOCUS_WITHIN_RING_CLASS,
        "flex gap-4 p-4 focus-within:border-ring/40",
      )}
      aria-label={`Watch room: ${room.movie_title}`}
    >
      {/* self-start keeps the 2:3 box from stretching to the card's height,
          which cropped the poster to a 64 px column. */}
      <div className="relative aspect-2/3 w-16 shrink-0 self-start overflow-hidden rounded-lg bg-muted">
        {posterUrl ? (
          <img
            src={posterUrl}
            alt=""
            width={64}
            height={96}
            loading="lazy"
            decoding="async"
            className={cn("size-full object-cover", CARD_MEDIA_HOVER_CLASS)}
          />
        ) : (
          <div className="flex size-full items-center justify-center">
            <Film className="size-6 text-muted-foreground" aria-hidden="true" />
          </div>
        )}
      </div>

      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <h3 className="truncate text-sm font-semibold text-foreground">
              {room.movie_title}
            </h3>

            <p className="mt-0.5 truncate text-xs text-muted-foreground">
              Hosted by {room.owner.name}
              {room.is_owner && (
                <span className="ml-1 text-primary">(you)</span>
              )}
            </p>
          </div>

          {room.is_owner ? (
            <div className="flex shrink-0 items-center gap-1">
              <Button
                ref={editButtonRef}
                variant="ghost-muted"
                size="icon-sm"
                aria-label={`Edit invitees for ${room.movie_title}`}
                onClick={() => setEditOpen(true)}
              >
                <UserPen className="size-4" aria-hidden="true" />
              </Button>
              <Button
                ref={closeRoomButtonRef}
                variant="ghost-destructive"
                size="icon-sm"
                aria-label={`Close watch room for ${room.movie_title}`}
                onClick={() => setConfirmOpen(true)}
              >
                <Trash2 className="size-4" aria-hidden="true" />
              </Button>
            </div>
          ) : (
            <Button
              ref={leaveButtonRef}
              variant="ghost-destructive"
              size="icon-sm"
              aria-label={`Leave watch room for ${room.movie_title}`}
              onClick={() => setLeaveOpen(true)}
            >
              <LogOut className="size-4" aria-hidden="true" />
            </Button>
          )}
        </div>

        {room.members.length > 0 && (
          <div className="mt-3 rounded-xl border border-border bg-background/40 p-3">
            <div className="flex items-center gap-2">
              <Users className="size-3.5 text-muted-foreground" aria-hidden="true" />
              <p className="text-xs font-medium text-muted-foreground">
                {pluralize(room.members.length, "member")}
              </p>
            </div>

            <div className="mt-2 flex -space-x-2">
              {shownMembers.map(member => (
                <Avatar
                  key={member.id}
                  className="size-7 border-2 border-border"
                >
                  {member.avatar ? (
                    <AvatarImage
                      src={getMediaImageUrl(member.avatar) ?? undefined}
                      alt={member.name}
                    />
                  ) : null}
                  <AvatarFallback className="bg-accent text-2xs font-semibold text-foreground">
                    {getInitials(member.name, "?")}
                  </AvatarFallback>
                </Avatar>
              ))}
              {overflow > 0 && (
                <span className="flex size-7 items-center justify-center rounded-full border-2 border-border bg-muted text-2xs font-semibold text-muted-foreground">
                  +{overflow}
                </span>
              )}
            </div>

            <p className="mt-2 text-xs/5 text-muted-foreground">
              {membersSummary}
            </p>
          </div>
        )}

        <div className="mt-4 flex items-center gap-2">
          <Link
            to="/watch-rooms/$id"
            params={{ id: room.id }}
            className={buttonVariants()}
            aria-label={`Join watch room for ${room.movie_title}`}
          >
            Join room
          </Link>
        </div>
      </div>

      {room.is_owner ? (
        <>
          <DeleteWatchRoomDialog
            roomId={room.id}
            movieTitle={room.movie_title}
            open={confirmOpen}
            onOpenChange={setConfirmOpen}
            restoreFocusRef={closeRoomButtonRef}
          />
          <EditWatchRoomMembersDialog
            roomId={room.id}
            movieTitle={room.movie_title}
            inviteeIds={room.members
              .filter(member => member.id !== room.owner.id)
              .map(member => member.id)}
            open={editOpen}
            onOpenChange={setEditOpen}
            restoreFocusRef={editButtonRef}
          />
        </>
      ) : (
        <LeaveWatchRoomDialog
          roomId={room.id}
          movieTitle={room.movie_title}
          hostName={room.owner.name}
          open={leaveOpen}
          onOpenChange={setLeaveOpen}
          restoreFocusRef={leaveButtonRef}
        />
      )}
    </article>
  );
}
