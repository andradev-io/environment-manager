import { Navigate, Route, Routes } from 'react-router-dom'
import { Shell } from './components/layout/Shell'
import { ProtectedRoute } from './components/layout/ProtectedRoute'
import { SetupGate } from './components/setup/SetupGate'
import { Login } from './pages/Login'
import { Setup } from './pages/Setup'
import { Machines } from './pages/Machines'
import { MachineDetail } from './pages/MachineDetail'
import { Profiles } from './pages/Profiles'
import { ProfileDetail } from './pages/ProfileDetail'
import { Audit } from './pages/Audit'
import { Templates } from './pages/Templates'
import { ConfigServers } from './pages/ConfigServers'
import { Tokens } from './pages/Tokens'
import { Webhooks } from './pages/Webhooks'

export function App() {
  return (
    <SetupGate>
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="/setup" element={<Setup />} />
        <Route element={<ProtectedRoute />}>
          <Route element={<Shell />}>
            <Route path="/machines" element={<Machines />} />
            <Route path="/machines/:name" element={<MachineDetail />} />
            <Route path="/profiles" element={<Profiles />} />
            <Route path="/profiles/:name" element={<ProfileDetail />} />
            <Route path="/audit" element={<Audit />} />
            <Route path="/templates" element={<Templates />} />
            <Route path="/config-servers" element={<ConfigServers />} />
            <Route path="/tokens" element={<Tokens />} />
            <Route path="/webhooks" element={<Webhooks />} />
          </Route>
        </Route>
        <Route path="*" element={<Navigate to="/machines" replace />} />
      </Routes>
    </SetupGate>
  )
}
