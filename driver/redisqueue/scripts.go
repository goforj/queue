package redisqueue

import "github.com/gomodule/redigo/redis"

// All keys in a script share a physical queue. Keep script arguments independent of user job IDs.
const common = `
local seq,jobs,due,owners,attempts,failed,errors,paused,history,states=unpack(KEYS,1,10)
local indexes={pending=KEYS[11],scheduled=KEYS[12],active=KEYS[13],retry=KEYS[14],archived=KEYS[15]}
local tm=redis.call("TIME")
local now=tm[1]*1000+math.floor(tm[2]/1000)
local function change(id,state,at)
 local prev=redis.call("HGET",states,id)
 if prev then redis.call("ZREM",indexes[prev],id) end
 if state then
  redis.call("HSET",states,id,state)
  redis.call("ZADD",indexes[state],at,id)
 else
  redis.call("HDEL",states,id)
 end
 if state and state~="archived" then redis.call("ZADD",due,at,id)
 else redis.call("ZREM",due,id) end
end
local function discard(id)
 change(id,nil)
 for _,key in ipairs({jobs,failed,attempts,errors,owners}) do redis.call("HDEL",key,id) end
end
local function archive(id,reason,limit)
 redis.call("HSET",failed,id,redis.call("HGET",jobs,id))
 redis.call("HDEL",jobs,id)
 redis.call("HDEL",owners,id)
 redis.call("HSET",errors,id,reason)
 change(id,"archived",now)
 local excess=redis.call("ZCARD",indexes.archived)-tonumber(limit)
 if excess>0 then
  for _,old in ipairs(redis.call("ZRANGE",indexes.archived,0,math.min(excess,64)-1)) do discard(old) end
 end
end
`

// Sequence numbers survive clears so an old admin request cannot address a newly queued job.
var enqueue = redis.NewScript(7, `
local seq,jobs,due,states,idx,unique,registry=unpack(KEYS)
local ttl=tonumber(ARGV[3])
if ttl>0 and redis.call("EXISTS",unique)==1 then return 0 end
if ARGV[5]~="" then redis.call("SADD",registry,ARGV[5]) end
local tm=redis.call("TIME")
local at=tm[1]*1000+math.floor(tm[2]/1000)+tonumber(ARGV[2])
redis.call("INCR",seq)
local n=redis.call("GET",seq)
local id=ARGV[4]..":"..string.rep("0",20-#n)..n
redis.call("HSET",jobs,id,ARGV[1])
redis.call("HSET",states,id,ARGV[6])
redis.call("ZADD",idx,at,id)
redis.call("ZADD",due,at,id)
if ttl>0 then redis.call("SET",unique,id,"PX",ttl) end
return 1
`)

var reserve = redis.NewScript(15, common+`
if redis.call("EXISTS",paused)==1 then return nil end
local id=redis.call("ZRANGEBYSCORE",due,"-inf",now,"LIMIT",0,1)[1]
if not id then return nil end
change(id,"active",now+ARGV[2])
redis.call("HSET",owners,id,ARGV[1])
return {id,redis.call("HGET",jobs,id),redis.call("HGET",attempts,id) or "0"}
`)

// A minute ring bounds history even when jobs arrive continuously for years.
var transition = redis.NewScript(15, common+`
local id,token,op=ARGV[1],ARGV[2],ARGV[3]
if redis.call("HGET",owners,id)~=token or tonumber(redis.call("ZSCORE",due,id))<=now then return 0 end
if op=="renew" then
 redis.call("ZADD",due,now+ARGV[4],id)
 redis.call("ZADD",indexes.active,now+ARGV[4],id)
 return 1
end
if op~="ack" and op~="fail" and op~="release" and op~="retry" then return redis.error_reply("unknown transition") end
if op~="release" then
 local minute=math.floor(now/60000)
 local slot=minute%10080
 local raw=redis.call("HGET",history,slot)
 local point=raw and cjson.decode(raw) or {}
 if point[1]~=minute then point={minute,0,0} end
 point[2]=point[2]+1
 if op~="ack" then point[3]=point[3]+1 end
 redis.call("HSET",history,slot,cjson.encode(point))
end
if op=="retry" or op=="release" then
 if op=="retry" then redis.call("HINCRBY",attempts,id,1) end
 redis.call("HSET",errors,id,ARGV[5])
 redis.call("HDEL",owners,id)
 change(id,"retry",now+ARGV[4])
elseif op=="fail" then archive(id,ARGV[5],ARGV[6])
else discard(id) end
return 1
`)

var control = redis.NewScript(16, common+`
local op,id=ARGV[1],ARGV[2]
if op=="pause" then
 if ARGV[4]~="" then redis.call("SADD",KEYS[16],ARGV[4]) end
 redis.call("SET",paused,"1") return 1 end
if op=="resume" then redis.call("DEL",paused) return 1 end
if op=="clear" then
 for _,i in ipairs({2,3,4,5,6,7,10,11,12,13,14,15}) do redis.call("UNLINK",KEYS[i]) end
 return 1
end
local state=redis.call("HGET",states,id)
if not state then return 0 end
if op=="cancel" and state~="archived" then archive(id,"cancelled",ARGV[3])
elseif op=="delete" and state~="active" then discard(id)
elseif op=="retry" and (state=="scheduled" or state=="retry" or state=="archived") then
 if state=="archived" then
  redis.call("HSET",jobs,id,redis.call("HGET",failed,id))
  redis.call("HDEL",failed,id)
 end
 change(id,"pending",now)
else return -1 end
return 1
`)

var list = redis.NewScript(15, common+`
local key=indexes[ARGV[1]]
local result={redis.call("ZCARD",key)}
for _,id in ipairs(redis.call("ZRANGE",key,ARGV[2],ARGV[3])) do
 table.insert(result,{id,redis.call("HGET",jobs,id) or redis.call("HGET",failed,id),
  redis.call("HGET",attempts,id) or "0",redis.call("HGET",errors,id) or "",redis.call("ZSCORE",key,id)})
end
return result
`)

var snapshot = redis.NewScript(15, common+`
return {redis.call("ZCARD",indexes.pending),redis.call("ZCARD",indexes.active),
 redis.call("ZCARD",indexes.scheduled),redis.call("ZCARD",indexes.retry),
 redis.call("ZCARD",indexes.archived),redis.call("EXISTS",paused),
 math.floor(now/60000),redis.call("HVALS",history)}
`)
