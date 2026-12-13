import VolumeOffIcon from '@mui/icons-material/VolumeOff'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import { useRef, useState } from 'react'
import type { Recording } from '../../content'
import { useLang } from '../../lang'

const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`

interface Props {
  recording: Recording
  /** Accessible name of the video, also used to name its list of steps. */
  title: string
  /** Language of the recording and its chapter labels. */
  lang: string
}

/** A recorded walkthrough, with one button per step that jumps to it. Key it by file to reset on a new recording. */
export function ChapterVideo({ recording, title, lang }: Props) {
  const { video: file, poster, chapters } = recording
  const { t } = useLang()
  const video = useRef<HTMLVideoElement>(null)
  const [time, setTime] = useState(-1)
  const [muted, setMuted] = useState(true)
  const current = chapters.filter((c) => time >= c.at - 0.3).length - 1

  const play = (at: number) => {
    const v = video.current
    if (!v) return
    v.currentTime = at
    setTime(at)
    // A browser may refuse to start playback; the controls still work.
    v.play()?.catch(() => {})
  }

  const unmute = () => {
    const v = video.current
    if (!v) return
    v.muted = false
    setMuted(false)
    v.play()?.catch(() => {})
  }

  return (
    <>
      <Box sx={{ position: 'relative' }}>
        <Box
          component="video"
          ref={video}
          controls
          muted
          playsInline
          preload="none"
          poster={`media/${poster}`}
          src={`media/${file}`}
          aria-label={title}
          onTimeUpdate={(e) => setTime(e.currentTarget.currentTime)}
          onVolumeChange={(e) => setMuted(e.currentTarget.muted)}
          sx={{ display: 'block', width: '100%', height: 'auto', aspectRatio: '16 / 9', border: 1, borderColor: 'divider', borderRadius: '12px', bgcolor: '#1e1e2e' }}
        />
        {muted && (
          <Button
            size="small"
            variant="contained"
            startIcon={<VolumeOffIcon />}
            onClick={unmute}
            sx={{ position: 'absolute', top: 8, right: 8 }}
          >
            {t.muted}
          </Button>
        )}
      </Box>
      <Box
        component="ol"
        aria-label={`${t.steps}: ${title}`}
        sx={{ m: 0, p: 0, listStyle: 'none', display: 'grid', gap: 0.5, gridTemplateColumns: { xs: '1fr', sm: '1fr 1fr' }, gridAutoFlow: { sm: 'column' }, gridTemplateRows: { sm: `repeat(${Math.ceil(chapters.length / 2)}, auto)` } }}
      >
        {chapters.map((c, i) => (
          <li key={c.at}>
            <Button
              fullWidth
              size="small"
              color={i === current ? 'primary' : 'inherit'}
              variant={i === current ? 'outlined' : 'text'}
              aria-current={i === current ? 'step' : undefined}
              onClick={() => play(c.at)}
              sx={{ justifyContent: 'flex-start', gap: 1.5, textAlign: 'left', minHeight: { xs: 40, sm: 32 } }}
            >
              <Box component="span" sx={{ color: 'text.secondary', fontVariantNumeric: 'tabular-nums' }}>{clock(c.at)}</Box>
              <span lang={lang}>{c.label}</span>
            </Button>
          </li>
        ))}
      </Box>
    </>
  )
}
