-- Run on the old database using a temporary read-only export account.
-- Select one bot by its numeric ID. No old answers, messages, tokens or links.
-- Compare textual bot keys as strings even when the caller supplied a number.
SET @bot = CAST(@bot AS BINARY);
START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY;
SELECT JSON_OBJECT('Kind','group','Source',CONCAT(bot,':group:',id),'Chat',chat,'Title',title,'Type',type,'Rules',rules)
 FROM tg_groups WHERE bot=@bot ORDER BY id;
SELECT JSON_OBJECT('Kind','member','Source',CONCAT(g.bot,':member:',m.id),'Chat',g.chat,'UID',m.uid,'Phase',m.phase,'Manual',m.manual_until,'Owned',m.owned_until,'Conflict',CAST(IF(m.conflict,'true','false') AS JSON),'Stamp',m.membership_date)
 FROM tg_members m JOIN tg_groups g ON m.group_id=g.id WHERE g.bot=@bot ORDER BY m.id;
SELECT JSON_OBJECT('Kind','action','Source',CONCAT(bot,':action:',id),'Chat',chat,'UID',target,'Action',action,'Result',result,'Delivery',delivery,'Stamp',created)
 FROM tg_actions WHERE bot=@bot ORDER BY id;
SELECT JSON_OBJECT('Kind','directory','Source',CONCAT(bot,':chat:',id),'Chat',chat,'Title',title,'State',state)
 FROM tg_bot_chats WHERE bot=@bot ORDER BY id;
COMMIT;
