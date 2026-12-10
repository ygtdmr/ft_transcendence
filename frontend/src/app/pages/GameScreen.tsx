import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';

import { ProfileMenu } from '@features/profile/components/ProfileMenu';
import { usePlayerAvatars } from '@features/profile/hooks/usePlayerAvatars';
import {
  ActionFeedback,
  ClueForm,
  ClueSentPanel,
  ClueText,
  ConfirmGuessButton,
  PassButton,
  StatusPanel,
} from '@features/game/components/CluePanel';
import { GameBoard } from '@features/game/components/GameBoard';
import { MatchLog } from '@features/game/components/MatchLog';
import {
  DecisionNote,
  ResultReason,
  ResultsDialog,
  WinnerHeadline,
} from '@features/game/components/ResultsDialog';
import type { MatchResult, ResultDecision } from '@features/game/components/ResultsDialog';
import { ScoreBoard } from '@features/game/components/ScoreBoard';
import { StaffingDialog } from '@features/game/components/StaffingDialog';
import type { SeatClaim } from '@features/game/components/StaffingDialog';
import { TeamStatusCard, TeamSummary } from '@features/game/components/TeamStatus';
import { TurnHeading, TurnTimer } from '@features/game/components/TurnHeading';
import { useGameActions } from '@features/game/hooks/useGameActions';
import { gameStage, guessableSelection, isGameOver } from '@features/game/model/gameView';
import { lineupOf } from '@features/game/model/lineup';
import type { GameStage } from '@features/game/model/gameView';
import { useGameStore } from '@features/game/store/gameStore';
import { KickDialog } from '@features/room/components/RoomOverlays';
import { UnseatedMembers } from '@features/room/components/TeamPanel';
import { useKickMember } from '@features/room/hooks/useKickMember';
import { useReturnToLobby } from '@features/room/hooks/useReturnToLobby';
import { useRoomCommands } from '@features/room/hooks/useRoomCommands';
import { useRoomStore } from '@features/room/store/roomStore';
import { useSecondsUntil } from '@shared/hooks';
import { useSessionStore } from '@shared/stores';
import type { Game, PlayingRole, Room, RoomMember, Team } from '@shared/types';
import { Button, Icon } from '@shared/ui';
import { RoomCommandError } from '@shared/websocket';
import { cn } from '@shared/utils';

import * as styles from './GameScreen.styles';

/** Seconds after the end of a match before a player who has not decided goes back to the lobby. */
const AUTO_RETURN_SECONDS = 10;

/** The panel above the board for the player's stage. */
function StagePanel({
  game,
  stage,
  role,
  actions,
  result,
  decision,
  onShowResults,
}: {
  game: Game;
  stage: GameStage;
  role: PlayingRole | null;
  actions: ReturnType<typeof useGameActions>;
  result: MatchResult | null;
  decision: ResultDecision | null;
  onShowResults: () => void;
}) {
  const { t } = useTranslation();
  const { team, phase, clue, guesses_remaining: guesses } = game.current_turn;
  const teamName = t(`game.team.${team}`);

  switch (stage) {
    case 'CLUE':
      // The form lives for one clue phase, so a new turn always starts from an empty form.
      // Only unrevealed words are refused; a revealed card's word may be a clue.
      return (
        <ClueForm
          actions={actions}
          boardWords={game.board.filter((card) => !card.revealed).map((card) => card.word)}
        />
      );
    case 'CLUE_SENT':
      return clue ? <ClueSentPanel clue={clue} guessesRemaining={guesses} /> : null;
    case 'GUESSING': {
      const selected = guessableSelection(game, stage, actions.selectedCard);
      return (
        <StatusPanel
          tone="strong"
          actionInline
          title={clue ? <ClueText clue={clue} /> : null}
          body={
            selected
              ? t('game.guess.selected', { word: selected.word })
              : t('game.clue.guesses', { count: guesses ?? 0 })
          }
          action={
            <div className={styles.guessActions}>
              <ConfirmGuessButton actions={actions} selectedWord={selected?.word ?? null} />
              <PassButton actions={actions} enabled={(guesses ?? 0) > 0} />
            </div>
          }
        />
      );
    }
    case 'WAITING_FOR_CLUE':
      return (
        <StatusPanel
          waiting
          title={t('game.status.waitingTitle')}
          body={t('game.status.waitingBody')}
          action={<PassButton actions={actions} enabled={false} />}
        />
      );
    case 'OPPONENT_TURN': {
      const waitingLine = t(
        phase === 'GUESSING' ? 'game.status.opponentGuessing' : 'game.status.opponentClue',
        { team: teamName },
      );
      // While the other team guesses, everyone sees the clue they are playing, as the title.
      const showClue = phase === 'GUESSING' && clue !== null;
      return (
        <StatusPanel
          waiting
          title={showClue ? <ClueText clue={clue} /> : waitingLine}
          body={
            showClue
              ? waitingLine
              : t(
                  role === 'SPYMASTER'
                    ? 'game.status.spymasterOpponentBody'
                    : 'game.status.opponentBody',
                )
          }
          action={role === 'OPERATIVE' ? <PassButton actions={actions} enabled={false} /> : null}
        />
      );
    }
    case 'UNSEATED':
      return (
        <StatusPanel
          waiting
          title={t('game.status.unseatedTitle')}
          body={t('game.status.unseatedBody')}
        />
      );
    case 'PAUSED':
      return (
        <StatusPanel
          waiting
          title={t('game.status.pausedTitle')}
          body={t('game.status.pausedBody')}
        />
      );
    case 'GAME_OVER':
      return result ? (
        <StatusPanel
          tone="strong"
          title={<WinnerHeadline winner={result.winner} />}
          body={<ResultReason result={result} />}
          className={styles.overPanel}
          actionClassName={styles.overAction}
          action={
            decision && (
              <div className={styles.overActions}>
                <button type="button" onClick={onShowResults} className={styles.overSecondary}>
                  {t('game.results.showResults')}
                </button>
                <Button
                  sizeClassName={styles.overButton}
                  onClick={() =>
                    !decision.returning && !decision.leaving && decision.onBackToLobby()
                  }
                  aria-disabled={decision.returning || decision.leaving || undefined}
                  aria-busy={decision.returning || undefined}
                >
                  {t(decision.returning ? 'game.results.returning' : 'game.results.backToLobby')}
                </Button>
              </div>
            )
          }
        />
      ) : null;
  }
}

/** Messages for a seat claim the server turned down. */
function claimFailure(error: unknown): string | null {
  if (!(error instanceof RoomCommandError)) return 'room.ready.errors.generic';
  switch (error.code) {
    case 'CONNECTION_LOST':
      return null;
    case 'ROLE_CONFLICT':
      return 'room.ready.errors.roleConflict';
    case 'INVALID_ROOM_STATE':
      return 'game.staffing.claimClosed';
    case 'NOT_SENT':
      return 'room.ready.errors.offline';
    default:
      return 'room.ready.errors.generic';
  }
}

/** A joiner's claim of the free seat during the pause, with its feedback. */
function useSeatClaim(): SeatClaim {
  const commands = useRoomCommands();
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  const busy = useRef(false);

  const onClaim = useCallback(
    (team: Team, role: PlayingRole) => {
      if (busy.current) return;
      busy.current = true;
      setPending(true);
      setFailure(null);
      commands
        .selectRole(team, role)
        .catch((error: unknown) => setFailure(claimFailure(error)))
        .finally(() => {
          busy.current = false;
          setPending(false);
        });
    },
    [commands],
  );

  return { onClaim, pending, failure };
}

/**
 * The Game Board: one screen for every state of the match, for Spymasters and Operatives
 * alike. What it draws follows the server's game state and the player's own
 * seat — whose turn it is, the phase, the clue, the guesses left, the board as the server
 * projected it for this player, the score and the result. Every action goes to the server,
 * and the screen changes only when the server's events arrive, so all players converge on
 * the same match. A refresh or a reconnect rebuilds it from the fresh snapshot.
 *
 * When a team loses its only Spymaster or its last Operative, the server pauses the match
 * and the Game Paused dialog counts down to the room's shutdown; a player who joins the
 * paused room takes the free seat from there. Once the match has a result, each player decides on their own:
 * Back to Lobby or Exit, before the server's deadline.
 *
 * Desktop draws the 1920×1080 design at 80%: the scoreboard hangs from the top edge, the
 * team cards flank the clue panel and the board. Phones and tablets stack the heading,
 * the panel and the board, with the two lineups at the foot.
 */
export function GameScreen({
  room,
  game,
  leaving,
  onLeave,
  overlaysHidden,
}: {
  room: Room;
  game: Game;
  leaving: boolean;
  onLeave: () => void;
  /** The Leave confirmation is open over the screen, so the screen's own dialogs step aside. */
  overlaysHidden: boolean;
}) {
  const { t } = useTranslation();
  const userId = useSessionStore((state) => state.user?.user_id);
  const departure = useGameStore((state) => state.departure);
  const clockOffsetMs = useRoomStore((state) => state.clockOffsetMs);
  const actions = useGameActions();
  const kick = useKickMember();
  const claim = useSeatClaim();
  const back = useReturnToLobby();
  const { dismissFeedback, clearSelection } = actions;

  const me: RoomMember | null = room.players.find((p) => p.user_id === userId) ?? null;
  const seat = { team: me?.team ?? null, role: me?.role ?? null };
  const stage = gameStage(game, seat);
  const spymasterLayout = stage === 'CLUE' || stage === 'CLUE_SENT';
  const profileAvatar = usePlayerAvatars(room.players.map((p) => p.user_id));
  const avatarFor = (id: number) =>
    room.players.find((p) => p.user_id === id)?.avatar_url || profileAvatar(id);
  const participants = useMemo(() => room.players.filter((p) => p.role !== null), [room.players]);
  const red = useMemo(() => lineupOf(participants, 'RED'), [participants]);
  const blue = useMemo(() => lineupOf(participants, 'BLUE'), [participants]);
  const unseated = room.players.filter((p) => p.role === null);

  const isHost = userId !== undefined && room.host_user_id === userId;
  const onKick = isHost ? kick.request : undefined;
  const kickFor = (member: RoomMember) =>
    isHost && member.user_id !== userId ? kick.request : undefined;

  const over = isGameOver(game);
  const result: MatchResult | null =
    over && game.winner
      ? { winner: game.winner, reason: game.end_reason, score: game.score }
      : null;

  const deciding = me?.state === 'POST_GAME';
  const secondsLeft = useSecondsUntil(
    deciding ? (room.post_game?.deadline_at ?? null) : null,
    clockOffsetMs,
  );
  // Counted from the server's end of the match, so a reload or a reconnect keeps the same moment.
  const autoReturnAt =
    deciding && game.finished_at
      ? new Date(Date.parse(game.finished_at) + AUTO_RETURN_SECONDS * 1_000).toISOString()
      : null;
  const autoReturnSeconds = useSecondsUntil(autoReturnAt, clockOffsetMs);
  const autoReturned = useRef<number | null>(null);
  const { returnToLobby } = back;
  useEffect(() => {
    // Once per match: a refused return is not tried again, and Exit or the open Leave
    // confirmation wins over it.
    if (autoReturnSeconds !== 0 || leaving || overlaysHidden || back.status !== 'IDLE') return;
    if (autoReturned.current === game.game_id) return;
    autoReturned.current = game.game_id;
    void returnToLobby();
  }, [autoReturnSeconds, leaving, overlaysHidden, back.status, game.game_id, returnToLobby]);

  const decision: ResultDecision | null = deciding
    ? {
        secondsLeft,
        autoReturnSeconds,
        returning: back.status === 'RETURNING',
        returnFailed: back.status === 'FAILED',
        leaving,
        onBackToLobby: () => void back.returnToLobby(),
        onExit: onLeave,
      }
    : null;

  const [resultsDismissed, setResultsDismissed] = useState<number | null>(null);
  const resultsOpen =
    result !== null && decision !== null && resultsDismissed !== game.game_id && !overlaysHidden;
  const paused = stage === 'PAUSED' && game.staffing !== undefined;

  // A server answer belongs to the turn it was sent in; a new turn starts clean.
  const turnKey = `${game.current_turn.team}:${game.current_turn.phase}`;
  useEffect(() => {
    dismissFeedback();
    clearSelection();
  }, [turnKey, dismissFeedback, clearSelection]);

  const roleBadge = seat.role ? t(`room.ready.role.${seat.role}`) : undefined;
  const leaveLabel = deciding ? 'game.results.exit' : 'game.leave';

  return (
    <main className={styles.page}>
      <div className={styles.stage}>
        <header className={styles.header}>
          <button
            type="button"
            onClick={onLeave}
            aria-haspopup={deciding ? undefined : 'dialog'}
            aria-label={t(leaveLabel)}
            className={styles.leave}
          >
            <Icon name="logout" />
          </button>
          <ScoreBoard score={game.score} variant="pill" className={styles.scorePill} />
          <ScoreBoard score={game.score} variant="tab" className={styles.scoreTab} />
          <ProfileMenu variant="game" badge={roleBadge} className={styles.profile} />
        </header>

        <div className={styles.center}>
          <TurnHeading game={game} className={styles.heading} />
          <TurnTimer game={game} clockOffsetMs={clockOffsetMs} />
          {spymasterLayout && (
            <p className={styles.instruction}>{t(`game.instruction.${stage}`)}</p>
          )}

          <div
            className={cn(
              styles.body,
              spymasterLayout ? styles.bodySpymaster : styles.bodyOperative,
            )}
          >
            <TeamStatusCard
              lineup={red}
              avatarFor={avatarFor}
              kickFor={kickFor}
              className={styles.teamCard}
            />
            <div
              className={cn(
                styles.column,
                spymasterLayout ? styles.columnSpymaster : styles.columnOperative,
              )}
            >
              <StagePanel
                game={game}
                stage={stage}
                role={seat.role}
                actions={actions}
                result={result}
                decision={decision}
                onShowResults={() => setResultsDismissed(null)}
              />
              {stage === 'GAME_OVER' && decision && !resultsOpen && (
                <DecisionNote decision={decision} />
              )}
              <ActionFeedback actions={actions} action="guess" className={styles.guessFeedback} />
              <GameBoard
                game={game}
                stage={stage}
                role={seat.role}
                actions={actions}
                language={room.language}
              />
              <MatchLog
                history={game.history}
                currentName={(id) => room.players.find((p) => p.user_id === id)?.username}
              />
            </div>
            <TeamStatusCard
              lineup={blue}
              avatarFor={avatarFor}
              kickFor={kickFor}
              className={styles.teamCard}
            />
          </div>
        </div>

        <div className={styles.summaries}>
          <TeamSummary lineup={red} />
          <TeamSummary lineup={blue} />
        </div>
        <UnseatedMembers
          members={unseated}
          avatarFor={avatarFor}
          selfId={userId}
          onKick={onKick}
          className={styles.unseated}
        />
      </div>

      {resultsOpen && result && decision && (
        <ResultsDialog
          result={result}
          decision={decision}
          onViewBoard={() => setResultsDismissed(game.game_id)}
        />
      )}
      {paused && game.staffing && !overlaysHidden && !kick.target && (
        <StaffingDialog
          staffing={game.staffing}
          departure={departure}
          clockOffsetMs={clockOffsetMs}
          claim={seat.role === null ? claim : null}
          onLeave={onLeave}
        />
      )}
      {!overlaysHidden && <KickDialog kick={kick} inMatch={room.status === 'IN_GAME'} />}
    </main>
  );
}
