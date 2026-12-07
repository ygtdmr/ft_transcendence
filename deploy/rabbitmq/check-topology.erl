%% Compares the running broker with definitions.json and returns what differs: [] when
%% it matches. scripts/sync-broker.sh runs it with `rabbitmqctl eval`, after replacing
%% DEFINITIONS_BASE64 with the file. It changes nothing.
%%
%% It exists because an import does not say when it could not apply something: a queue
%% that already exists with other arguments keeps them, the import still reports
%% success, and the broker runs without, say, its dead-letter exchange.
Defs = rabbit_json:decode(base64:decode(<<"DEFINITIONS_BASE64">>)),
Args = fun(M) -> lists:sort([{K, V} || {K, V} <- maps:to_list(M)]) end,
Fmt = fun(F, A) -> iolist_to_binary(io_lib:format(F, A)) end,
Show = fun([]) -> <<"none">>;
	(L) -> iolist_to_binary(lists:join(", ", [[K, "=", if is_binary(V) -> V; true -> io_lib:format("~w", [V]) end]
		|| {K, V} <- L])) end,
Queue = fun(Q) ->
	#{<<"name">> := N, <<"vhost">> := VH} = Q,
	Want = Args(maps:get(<<"arguments">>, Q, #{})),
	case rabbit_amqqueue:lookup(rabbit_misc:r(VH, queue, N)) of
		{ok, AQ} ->
			Have = lists:sort([{K, V} || {K, _Type, V} <- amqqueue:get_arguments(AQ)]),
			Durable = maps:get(<<"durable">>, Q, true),
			[Fmt("queue ~ts has arguments ~ts; the definitions say ~ts", [N, Show(Have), Show(Want)]) || Have =/= Want]
			++ [Fmt("queue ~ts has durable=~p; the definitions say ~p", [N, amqqueue:is_durable(AQ), Durable])
				|| amqqueue:is_durable(AQ) =/= Durable];
		_ -> [Fmt("queue ~ts is missing", [N])]
	end
end,
Exchange = fun(X) ->
	#{<<"name">> := N, <<"vhost">> := VH, <<"type">> := T} = X,
	case rabbit_exchange:lookup(rabbit_misc:r(VH, exchange, N)) of
		%% element 3 of the exchange record is its type
		{ok, Found} ->
			Type = atom_to_binary(element(3, Found)),
			[Fmt("exchange ~ts is of type ~ts; the definitions say ~ts", [N, Type, T]) || Type =/= T];
		_ -> [Fmt("exchange ~ts is missing", [N])]
	end
end,
Binding = fun(B) ->
	#{<<"source">> := S, <<"vhost">> := VH, <<"destination">> := D, <<"destination_type">> := DT,
	  <<"routing_key">> := K} = B,
	%% element 3 of the binding record is its routing key
	Keys = [element(3, Found) || Found <- rabbit_binding:list_for_source_and_destination(
		rabbit_misc:r(VH, exchange, S), rabbit_misc:r(VH, binary_to_atom(DT), D))],
	[Fmt("binding ~ts -> ~ts with key '~ts' is missing", [S, D, K]) || not lists:member(K, Keys)]
end,
lists:flatmap(Queue, maps:get(<<"queues">>, Defs, []))
	++ lists:flatmap(Exchange, maps:get(<<"exchanges">>, Defs, []))
	++ lists:flatmap(Binding, maps:get(<<"bindings">>, Defs, [])).
