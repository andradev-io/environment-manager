import Box from '@mui/material/Box'
import Container from '@mui/material/Container'
import { Footer } from './components/layout/Footer'
import { TopBar } from './components/layout/TopBar'
import { Demo } from './components/sections/Demo'
import { Features } from './components/sections/Features'
import { Hero } from './components/sections/Hero'
import { How } from './components/sections/How'
import { Install } from './components/sections/Install'

/** Single-page landing site: hero, install, demo, features, how it works. */
export default function App() {
  return (
    <Box sx={{ minHeight: '100dvh', display: 'flex', flexDirection: 'column' }}>
      <TopBar />
      <Container maxWidth={false} component="main" sx={{ maxWidth: 1100, flex: 1, px: { xs: 2, sm: 3 } }}>
        <Hero />
        <Install />
        <Demo />
        <Features />
        <How />
      </Container>
      <Footer />
    </Box>
  )
}
