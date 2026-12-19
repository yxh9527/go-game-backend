package dao

// Terminal sold keys can expire only after durable market ownership was
// confirmed. Active tickets and legacy unconfirmed ownership stay protected.
const scratchRetirementScript = `
local function sqlScratchInventory(ticket)
 return type(ticket.inventoryBatch)=='string' and string.sub(ticket.inventoryBatch,1,8)=='ggl-sql-'
end
local function scratchTerminal(state)
 local raw=redis.call('HGET',KEYS[3],ARGV[1])
 if not raw then error('SCRATCH_ROUND_MISSING') end
 local round=cjson.decode(raw);local ticket=round.scratch
 if round.state~=state or type(ticket)~='table' then error('SCRATCH_NOT_TERMINAL') end
 if tonumber(round.agent)~=tonumber(ARGV[4]) or tonumber(round.gameId)~=tonumber(ARGV[5]) or tonumber(ticket.userId)~=tonumber(ARGV[6]) or ticket.currency~=ARGV[7] or ticket.serialFull~=ARGV[8] or ticket.roundId~=ARGV[1] then error('SCRATCH_OWNER_MISMATCH') end
 local completed=type(round.settlement)=='table' and tonumber(round.settlement.completedAt) or nil
 if ARGV[10] then
  if not sqlScratchInventory(ticket) or not completed or completed~=tonumber(ARGV[10]) or round.settlement.status~='COMPLETED' then error('SCRATCH_SQL_SETTLEMENT_CHANGED') end
  if state=='SETTLED' then
   if round.settlement.mode~='NORMAL' or ticket.outcomePending==true then error('SCRATCH_SQL_SETTLEMENT_CHANGED') end
   ticket.claimed=true;ticket.claimedAt=completed*1000
  else
   if round.settlement.mode~='VOID_REFUND' then error('SCRATCH_SQL_SETTLEMENT_CHANGED') end
   ticket.refunded=true
  end
  ticket.mirrored=true;ticket.soldMirrored=true
 end
 if ticket.mirrored~=true then error('SCRATCH_NOT_MIRRORED') end
 if ticket.soldMirrored~=true then error('SCRATCH_SOLD_NOT_MIRRORED') end
 if not completed or completed<=0 then completed=tonumber(round.updatedAt) end
 local now=tonumber(ARGV[9])
 if not completed or completed<=0 or completed>now then error('SCRATCH_COMPLETION_TIME_INVALID') end
 local sold=redis.call('GET',KEYS[2])
 if sold and sold~=ARGV[1] then error('SCRATCH_SERIAL_OWNER_CHANGED') end
 return round,ticket,completed+3600-now
end
local function removeScratchPending(ticket,revealed)
 if redis.call('SISMEMBER',KEYS[1],ARGV[1])==0 then return end
 local id=ticket.inventoryBatch
 if type(id)~='string' or id=='' or not KEYS[5] then redis.call('SREM',KEYS[1],ARGV[1]);return end
 local field=id..':progress'
 local progress=redis.call('HGET',KEYS[5],field)
 if progress then
  local left,count,stamp=string.match(progress,'^(%d+):(%d+):(%d+)$')
  left,count=tonumber(left),tonumber(count)
  if not left or not count or left<1 or left+count>100 or redis.call('HEXISTS',KEYS[5],id)==0 then error('SCRATCH_INVENTORY_PROGRESS')end
  if revealed then count=count+1;stamp=tostring(math.max(tonumber(stamp),tonumber(ARGV[10] or ARGV[9]))) end
  redis.call('SREM',KEYS[1],ARGV[1])
  if left==1 then redis.call('HDEL',KEYS[5],id,field)
  else redis.call('HSET',KEYS[5],field,tostring(left-1)..':'..tostring(count)..':'..stamp) end
  return
 end
 -- Existing 20-card batches have no progress field. Keep their original cleanup.
 if string.sub(id,1,9)~='ggl-book-' then error('SCRATCH_INVENTORY_PROGRESS_MISSING')end
 redis.call('SREM',KEYS[1],ARGV[1])
 for i=0,19 do if redis.call('SISMEMBER',KEYS[1],id..string.format('-%02d',i))==1 then return end end
 redis.call('HDEL',KEYS[5],id)
end
local function retireScratchSold(remaining)
 if remaining<=0 then redis.call('DEL',KEYS[2]);return end
 local ttl=redis.call('PTTL',KEYS[2]);local bound=remaining*1000
 if ttl==-1 or ttl>bound then redis.call('PEXPIRE',KEYS[2],bound) end
end
`

const dropScratchPendingScript = scratchRetirementScript + `
local round,ticket,remaining=scratchTerminal('VOIDED')
if ticket.refunded~=true then return redis.error_reply('SCRATCH_NOT_REFUNDED') end
if KEYS[5] then local t=redis.call('TYPE',KEYS[5]).ok;if t~='none' and t~='hash' then return redis.error_reply('SCRATCH_INVENTORY_TYPE')end end
local updated
if sqlScratchInventory(ticket) and not ticket.inventoryClosed then ticket.inventoryClosed=true;updated=cjson.encode(round) end
removeScratchPending(ticket,false);retireScratchSold(remaining)
if updated then redis.call('HSET',KEYS[3],ARGV[1],updated) end
return 1
`
