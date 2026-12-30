import {
  contribute, defineFacet, idOf, plugin, sessionOf, ThingsList, until,
  type PluginName, type SessionId
} from '@earendil-works/pi-roam/v1'
import { ThisDevice, type MachineId } from '@earendil-works/pi-roam/v1/environments'
import { makeWorkspace, OneThing, ServerCommands, ServerRuntime, Things } from '@earendil-works/pi-roam/v1/server'
import { AgentKind, SessionControl, SessionWorkspace } from '@earendil-works/pi-roam/v1/sessions'

const name = 'apx.flow' as PluginName
const flow = plugin(name)

// Only the owner's local command channel. Never adopt another session.
export default defineFacet(host => {
  contribute(host, flow.id('relay'), self => {
    const runtime = self.registry(ServerRuntime)
    const sessions = new Map<string, { id: SessionId; folder: string; main: string; last: string; busy: boolean }>()
    self.contribute(ServerCommands, {
      name: 'apx-flow',
      async run(context, args) {
        if (!args || typeof args !== 'object' || Array.isArray(args)) throw new Error('Invalid request')
        const { op, workspace, session, message, text, previous, model, level } = args as Record<string, unknown>
        if (op === 'probe') return { version: 1 }
        if (typeof workspace !== 'string' || !workspace) throw new Error('Missing workspace')
        return runtime.value.host.root(async ctx => {
          const device = (await ctx.get(OneThing, { kind: ThisDevice.name })).thing.value
          if (!device) throw new Error('Local machine unavailable')
          const machine = device as MachineId
          let record = typeof session === 'string' ? sessions.get(session) : undefined
          if (op === 'create') {
            const things = await ctx.get(Things, {})
            const made = await makeWorkspace(things, SessionWorkspace, {
              workspace: await things.pi({}, ctx), name: 'API Proxy',
              by: { kind: 'person', person: await things.owner({}, ctx) },
              input: { shared: false, location: { kind: 'folder', location: { machine, folder: workspace } } }
            }, ctx)
            record = { id: sessionOf(made.workspace), folder: workspace, main: '', last: '', busy: false }
          }
          if (!record || record.folder !== workspace) throw new Error('Session unavailable')
          const id = record.id
          const list = await ctx.get(ThingsList, { workspace: id, kind: AgentKind.name, from: '' })
          const row = (await until(list.list, value => value.rows.length > 0, ctx)).rows.find(r => r.from === null)
          if (!row) throw new Error('Missing session agent')
          const agent = await ctx.get(AgentKind.contract, { workspace: id, thing: idOf(AgentKind, row)! })
          const conversation = await until(agent.main, key => key !== null, ctx)
          const chosen = agent.model.value
          const location = agent.location.value
          if (conversation === null || !chosen || location?.machine !== machine || location.folder !== workspace) {
            throw new Error('Check default model and workspace')
          }
          const result = { version: 1, session: id, workspace, model: `${chosen.provider}/${chosen.model}`, level: chosen.thinking }
          if (op === 'create') {
            record.main = conversation
            sessions.set(id, record)
            return result
          }
          if (record.main !== conversation || typeof message !== 'string' || !/^msg_apxf_[a-zA-Z0-9_-]+$/.test(message)) {
            throw new Error('Invalid turn')
          }
          if (op === 'config') return { ...result, message }
          const control = await ctx.get(SessionControl, { session: id })
          if (op === 'send') {
            if (record.busy || record.last !== (previous ?? '') || typeof text !== 'string' || !text || result.model !== model || (level !== 'default' && level !== result.level)) {
              throw new Error('Session changed')
            }
            record.busy = true
            try {
              const prior = await control.answer({ conversation, entries: 10 }, ctx)
              const sender = prior.answers.at(-1)?.author
              if (prior.state !== 'idle' || (!record.last && prior.answers.length > 0) || (record.last && (sender?.kind !== 'plugin' || sender.plugin !== name || sender.name !== record.last))) {
                throw new Error('Session busy or changed')
              }
              record.last = message
              await control.send({ conversation, text, author: { kind: 'plugin', plugin: name, name: message }, requestId: message }, ctx)
              return { ...result, message, state: 'queued' }
            } finally {
              record.busy = false
            }
          }
          if (op !== 'observe' || record.last !== message) throw new Error('Turn changed')
          const answer = await control.answer({ conversation, entries: 10 }, ctx)
          const last = answer.answers.at(-1)
          if (answer.state === 'working' || record.busy) return { ...result, message, state: 'working' }
          if (last?.author?.kind !== 'plugin' || last.author.plugin !== name || last.author.name !== message) {
            throw new Error('No correlated answer')
          }
          return { ...result, message, state: 'answered', text: last.text }
        }, context)
      }
    })
  })
})
